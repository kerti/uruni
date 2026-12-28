package backup

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/offsite"
)

// ADR-058 section 3 (#1013): the off-site failure streak is kept on disk beside the
// settings, its alert goes once per streak at 24h less the 5-minute tolerance, and a
// recovery mail follows an alerted streak. Rulings M2 (a change of destination keeps
// the mark; Remove ends the streak silently), M3 (alerted only once a send was
// accepted), M4 (the saved start is failure.since).

// fakeNotifier stands in for the alert mails. accept is what OffsiteFailing answers.
type fakeNotifier struct {
	mu     sync.Mutex
	accept bool
	// refuseRecovery makes every recovery mail refused, as a relay that is down.
	refuseRecovery bool
	failing        []notifiedFailing
	recovered      []time.Time
	// during, when set, runs inside each send: what happens while a mail is in flight.
	during func()
}

type notifiedFailing struct {
	since    time.Time
	category string
}

func (n *fakeNotifier) OffsiteFailing(_ context.Context, since time.Time, category string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.failing = append(n.failing, notifiedFailing{since, category})
	if n.during != nil {
		n.during()
	}
	return n.accept
}

func (n *fakeNotifier) OffsiteRecovered(_ context.Context, at time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.recovered = append(n.recovered, at)
	if n.during != nil {
		n.during()
	}
	return !n.refuseRecovery
}

func (n *fakeNotifier) counts() (failing, recovered int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.failing), len(n.recovered)
}

// streakFixture is an upFixture whose uploader keeps its streak in a directory of its own.
type streakFixture struct {
	*upFixture
	sdir   string
	notify *fakeNotifier
	now    time.Time
}

func newStreakFixture(t *testing.T) *streakFixture {
	t.Helper()
	f := &streakFixture{upFixture: newUpFixture(t), sdir: t.TempDir(), notify: &fakeNotifier{accept: true}}
	f.now = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	f.u.cfg.SettingsDir = f.sdir
	f.u.cfg.Notify = f.notify
	f.at(0)
	return f
}

// at puts the clock d after the streak's first failed run's instant (10:00 UTC).
func (f *streakFixture) at(d time.Duration) {
	now := f.now.Add(d)
	f.u.cfg.Now = func() time.Time { return now }
}

func (f *streakFixture) fail() {
	f.remote.mu.Lock()
	f.remote.listErr = accessDenied()
	f.remote.mu.Unlock()
}

func (f *streakFixture) heal() {
	f.remote.mu.Lock()
	f.remote.listErr = nil
	f.remote.mu.Unlock()
}

func (f *streakFixture) streak() (Streak, bool) {
	f.t.Helper()
	s, ok, err := LoadStreak(f.sdir)
	if err != nil {
		f.t.Fatalf("LoadStreak() = %v", err)
	}
	return s, ok
}

// restart is a new process over the same files: a fresh uploader, no memory of anything.
func (f *streakFixture) restart() {
	f.t.Helper()
	old := f.u
	f.u = NewUploader(UploaderConfig{
		BackupDir: f.dir, SettingsDir: f.sdir, Logger: old.cfg.Logger, Notify: f.notify, Now: old.cfg.Now,
		LoadSettings: old.cfg.LoadSettings, NewStore: old.cfg.NewStore, Prove: acceptAnyDump,
	})
	f.u.encrypt = cheapEncrypt
}

func TestFirstFailureSavesTheStreakAndItsStartIsTheStatusSince(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()

	s, ok := f.streak()
	if !ok || !s.Since.Equal(f.now) || s.Alerted {
		t.Fatalf("streak after the first failure = %+v, %v; want started at %v and not alerted", s, ok, f.now)
	}
	if info, err := os.Stat(filepath.Join(f.sdir, StreakFileName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("streak file = %v, %v; want mode 0600", info, err)
	}

	// A restart, and a later failing run: the status says when it began, not when this
	// process last saw a failure (M4).
	f.restart()
	f.at(3 * time.Hour)
	f.run()
	st := f.u.Status()
	if st.Failure == nil || !st.Failure.Since.Equal(f.now) {
		t.Fatalf("failure after a restart = %+v, want since %v", st.Failure, f.now)
	}
	if !st.Failure.At.Equal(f.now.Add(3 * time.Hour)) {
		t.Errorf("failure.At = %v, want the latest run's instant", st.Failure.At)
	}
}

func TestAlertDueAtTwentyFourHoursLessTheTolerance(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()

	f.at(24*time.Hour - PassTolerance - time.Second)
	f.run()
	if n, _ := f.notify.counts(); n != 0 {
		t.Fatalf("alerts at 23h54m59s = %d, want none yet", n)
	}

	f.at(24*time.Hour - PassTolerance)
	f.run()
	if n, _ := f.notify.counts(); n != 1 {
		t.Fatalf("alerts at exactly 23h55m = %d, want 1", n)
	}
	got := f.notify.failing[0]
	if !got.since.Equal(f.now) || got.category != string(offsite.CategoryAccessDenied) {
		t.Errorf("alert for (%v, %q), want (%v, access_denied)", got.since, got.category, f.now)
	}
	if s, _ := f.streak(); !s.Alerted {
		t.Errorf("streak after an accepted alert = %+v, want alerted", s)
	}
}

func TestAlertGoesOncePerStreakAcrossRunsAndRestarts(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run()
	f.at(26 * time.Hour)
	f.run()
	f.restart()
	f.at(49 * time.Hour)
	f.run()
	if n, _ := f.notify.counts(); n != 1 {
		t.Fatalf("alerts over four failing runs and a restart = %d, want exactly 1", n)
	}
}

func TestRecoveryMailFollowsAnAlertedStreakAndClearsIt(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run()

	f.heal()
	f.at(26 * time.Hour)
	f.run()
	n, rec := f.notify.counts()
	if n != 1 || rec != 1 {
		t.Fatalf("alerts, recoveries = %d, %d; want 1, 1", n, rec)
	}
	if !f.notify.recovered[0].Equal(f.now.Add(26 * time.Hour)) {
		t.Errorf("recovery instant = %v, want the healing run's", f.notify.recovered[0])
	}
	if _, ok := f.streak(); ok {
		t.Error("the streak file survived its recovery")
	}

	// And the next run says nothing more.
	f.at(27 * time.Hour)
	f.run()
	if _, rec := f.notify.counts(); rec != 1 {
		t.Errorf("recoveries after another clean run = %d, want still 1", rec)
	}
}

func TestAStreakThatEndsBeforeItsAlertEndsWithNoMail(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.heal()
	f.at(2 * time.Hour)
	f.run()
	if n, rec := f.notify.counts(); n != 0 || rec != 0 {
		t.Errorf("mails for a streak shorter than 24h = %d alerts, %d recoveries, want none", n, rec)
	}
	if _, ok := f.streak(); ok {
		t.Error("the streak file survived a clean run")
	}
	// A later failure is a new streak, with its own start.
	f.fail()
	f.at(5 * time.Hour)
	f.run()
	if s, _ := f.streak(); !s.Since.Equal(f.now.Add(5 * time.Hour)) {
		t.Errorf("the next streak began at %v, want its own first failure", s.Since)
	}
}

func TestTheBootListingNeverEndsAStreak(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run() // alerted

	f.heal()
	f.restart()
	f.runListing() // uploads nothing, so it is not a fully successful run
	if s, ok := f.streak(); !ok || !s.Alerted {
		t.Fatalf("streak after a clean boot listing = %+v, %v; want it kept and alerted", s, ok)
	}
	if _, rec := f.notify.counts(); rec != 0 {
		t.Errorf("recovery mails after a listing = %d, want none", rec)
	}
	f.run()
	if _, rec := f.notify.counts(); rec != 1 {
		t.Errorf("recovery mails after the first full run = %d, want 1", rec)
	}
}

// M3: a streak counts as alerted only once a send was accepted. A pass that finds no
// one to tell, or a relay that refuses, tries again at the next.
func TestAnAlertNobodyAcceptedIsTriedAgainAtTheNextPass(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.notify.accept = false
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run()
	f.at(26 * time.Hour)
	f.run()
	if n, _ := f.notify.counts(); n != 2 {
		t.Fatalf("attempts with nothing accepted = %d, want one per pass (2)", n)
	}
	if s, _ := f.streak(); s.Alerted {
		t.Fatal("the streak was marked alerted though no send was accepted")
	}

	f.notify.accept = true
	f.at(27 * time.Hour)
	f.run()
	f.at(28 * time.Hour)
	f.run()
	if n, _ := f.notify.counts(); n != 3 {
		t.Fatalf("attempts = %d, want 3: one more that was accepted, then no more", n)
	}
	if s, _ := f.streak(); !s.Alerted {
		t.Error("the streak is not alerted after an accepted send")
	}
}

// M2: a change of destination, key or passphrase leaves the streak and its mark.
func TestAChangeOfDestinationKeepsTheStreakAndItsMark(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run() // alerted

	f.set(func(s *offsite.Settings) { s.Bucket = "another-bucket"; s.KeyGeneration = 2 })
	f.u.SettingsChanged(f.settings)
	f.at(26 * time.Hour)
	f.run() // the new destination fails too

	if n, _ := f.notify.counts(); n != 1 {
		t.Errorf("alerts after a change of destination into a failing one = %d, want still 1", n)
	}
	st := f.u.Status()
	if st.Failure == nil || !st.Failure.Since.Equal(f.now) {
		t.Errorf("failure after the change = %+v, want the streak's own start %v", st.Failure, f.now)
	}

	f.heal()
	f.at(27 * time.Hour)
	f.run()
	if _, rec := f.notify.counts(); rec != 1 {
		t.Errorf("recovery mails after the first clean run on the new destination = %d, want 1", rec)
	}
}

// M2: Remove ends the streak with no mail.
func TestRemoveEndsTheStreakWithNoMail(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run() // alerted

	f.u.SettingsChanged(offsite.Settings{})
	if _, ok := f.streak(); ok {
		t.Fatal("the streak file survived Remove")
	}
	if _, rec := f.notify.counts(); rec != 0 {
		t.Errorf("recovery mails on Remove = %d, want none", rec)
	}

	// Adding a destination again starts a streak of its own.
	f.at(30 * time.Hour)
	f.run()
	if s, ok := f.streak(); !ok || s.Alerted || !s.Since.Equal(f.now.Add(30*time.Hour)) {
		t.Errorf("streak after re-adding = %+v, %v; want a fresh one", s, ok)
	}
}

// A run that finds the settings file holding no destination (removed by hand) drops
// a streak left over from before.
func TestASettingsFileWithNoDestinationDropsAStaleStreak(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.set(func(s *offsite.Settings) { *s = offsite.Settings{Passphrase: upPassphrase, KeyGeneration: 1} })
	f.run()
	if _, ok := f.streak(); ok {
		t.Error("a streak outlived the destination it was about")
	}
}

// Mail off keeps the streak, and the alert is owed once mail is on: the notifier
// answers false while mail is off, the mark stays down, and the first failing pass
// after mail is turned on sends it.
func TestAStreakThatCrossedTheLineWhileMailWasOffAlertsOnceMailIsOn(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.notify.accept = false // mail off: the alerter sends nothing and says so
	f.fail()
	f.run()
	f.at(30 * time.Hour)
	f.run()
	if s, ok := f.streak(); !ok || s.Alerted {
		t.Fatalf("streak with mail off = %+v, %v; want kept, not alerted", s, ok)
	}

	f.restart()
	f.notify.accept = true // the operator set a host and restarted
	f.at(31 * time.Hour)
	f.run()
	if s, _ := f.streak(); !s.Alerted {
		t.Error("the still-failing streak was not alerted once mail was on")
	}
}

// Without a Notify (a test, or no mail wired) the streak is still kept.
func TestNoNotifierStillKeepsTheStreak(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.u.cfg.Notify = nil
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run()
	f.heal()
	f.at(26 * time.Hour)
	f.run()
	if _, ok := f.streak(); ok {
		t.Error("the streak file survived a clean run with no notifier")
	}
}

// A streak file that is not one is no streak: the next failure writes a fresh one.
func TestAnUnreadableStreakFileIsNoStreak(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, StreakFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadStreak(dir); ok || err != nil {
		t.Errorf("LoadStreak(garbage) = _, %v, %v; want no streak and no error", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, StreakFileName), []byte(`{"since":"yesterday","alerted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadStreak(dir); ok || err != nil {
		t.Errorf("LoadStreak(bad time) = _, %v, %v; want no streak and no error", ok, err)
	}
}

func TestStreakRoundTripsAsWholeSecondsUTC(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "offsite")
	want := Streak{Since: time.Date(2026, 12, 25, 17, 0, 0, 0, time.FixedZone("WIB", 7*3600)), Alerted: true}
	if err := SaveStreak(dir, want); err != nil {
		t.Fatalf("SaveStreak() = %v", err)
	}
	got, ok, err := LoadStreak(dir)
	if err != nil || !ok || !got.Since.Equal(want.Since) || !got.Alerted {
		t.Fatalf("LoadStreak() = %+v, %v, %v; want %+v", got, ok, err, want)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, StreakFileName)) //nolint:gosec // a fixed name in the test's own temp directory
	if string(raw) != "{\"since\":\"2026-12-25T10:00:00Z\",\"alerted\":true}\n" {
		t.Errorf("file = %q, want whole seconds UTC with a Z", raw)
	}
	if err := RemoveStreak(dir); err != nil {
		t.Errorf("RemoveStreak() = %v", err)
	}
	if err := RemoveStreak(dir); err != nil {
		t.Errorf("RemoveStreak() of nothing = %v, want no error", err)
	}
}

// The streak file is no part of the off-site settings file and its sweep: writing the
// settings clears the settings' temps and never this file.
func TestSettingsSweepLeavesTheStreakAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := SaveStreak(dir, Streak{Since: time.Unix(1790000000, 0)}); err != nil {
		t.Fatal(err)
	}
	offsite.SweepTemps(dir)
	if _, ok, _ := LoadStreak(dir); !ok {
		t.Error("SweepTemps removed the streak file")
	}
}

// TestARefusedRecoveryMailIsRetriedAtEveryGoodRun: the maintainer applied M3 to the
// recovery mail on #1013. The streak file stays, marked recovered, until a send is
// accepted, and the mail always names the first good run.
func TestARefusedRecoveryMailIsRetriedAtEveryGoodRun(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.at(25 * time.Hour)
	f.run()

	f.heal()
	f.notify.refuseRecovery = true
	f.at(26 * time.Hour)
	f.run()
	s, ok := f.streak()
	if !ok || !s.RecoveredAt.Equal(f.now.Add(26*time.Hour)) {
		t.Fatalf("streak after a refused recovery = (%+v, %v), want kept and recovered at the healing run", s, ok)
	}
	f.at(27 * time.Hour)
	f.run()
	if _, rec := f.notify.counts(); rec != 2 {
		t.Fatalf("recovery attempts = %d, want 2 (one per good run)", rec)
	}

	f.notify.mu.Lock()
	f.notify.refuseRecovery = false
	f.notify.mu.Unlock()
	f.at(28 * time.Hour)
	f.run()
	n, rec := f.notify.counts()
	if n != 1 || rec != 3 {
		t.Fatalf("alerts, recovery attempts = %d, %d; want 1, 3", n, rec)
	}
	for i, at := range f.notify.recovered {
		if !at.Equal(f.now.Add(26 * time.Hour)) {
			t.Errorf("recovery attempt %d names %v, want the first good run", i, at)
		}
	}
	if _, ok := f.streak(); ok {
		t.Error("the streak file survived an accepted recovery mail")
	}
}

// #1033: a failure while the recovery mail is owed is the same streak. It counts from
// the new failure, no second alert goes however long it lasts, and the recovery mail
// goes once off-site works, naming that run.
func TestAFailureWhileTheRecoveryIsOwedContinuesTheStreak(t *testing.T) {
	t.Parallel()
	for name, restarted := range map[string]bool{"in one process": false, "across restarts": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newStreakFixture(t)
			restart := func() {
				if restarted {
					f.restart()
				}
			}
			f.fail()
			f.run()
			f.at(25 * time.Hour)
			f.run()
			f.heal()
			f.notify.refuseRecovery = true
			f.at(26 * time.Hour)
			f.run()

			f.fail()
			restart()
			f.at(27 * time.Hour)
			f.run()
			again := f.now.Add(27 * time.Hour)
			s, ok := f.streak()
			if !ok || !s.Since.Equal(again) || !s.Alerted || !s.RecoveredAt.IsZero() {
				t.Fatalf("streak = (%+v, %v), want it from the new failure, still alerted, no recovery", s, ok)
			}
			if fail := f.u.Status().Failure; fail == nil || !fail.Since.Equal(again) {
				t.Errorf("status failure = %+v, want since the new failure", fail)
			}

			restart()
			f.at(60 * time.Hour)
			f.run()
			if n, rec := f.notify.counts(); n != 1 || rec != 1 {
				t.Fatalf("alerts, recovery attempts a day into it = %d, %d; want still 1, 1", n, rec)
			}
			if s, _ := f.streak(); !s.Since.Equal(again) {
				t.Errorf("since after a second failing run = %v, want %v", s.Since, again)
			}

			f.heal()
			f.notify.mu.Lock()
			f.notify.refuseRecovery = false
			f.notify.mu.Unlock()
			restart()
			f.at(61 * time.Hour)
			f.run()
			if n, rec := f.notify.counts(); n != 1 || rec != 2 {
				t.Fatalf("alerts, recovery attempts = %d, %d; want 1, 2", n, rec)
			}
			if at := f.notify.recovered[1]; !at.Equal(f.now.Add(61 * time.Hour)) {
				t.Errorf("the recovery mail names %v, want the run that worked", at)
			}
			if _, ok := f.streak(); ok {
				t.Error("the streak survived an accepted recovery mail")
			}

			// Announced, it is over: the next failure is a streak of its own.
			f.fail()
			restart()
			f.at(62 * time.Hour)
			f.run()
			if s, ok := f.streak(); !ok || s.Alerted || !s.Since.Equal(f.now.Add(62*time.Hour)) {
				t.Errorf("streak after an announced recovery = (%+v, %v), want a new, unalerted one", s, ok)
			}
		})
	}
}

// changeDestination saves another bucket, as PUT /api/offsite does.
func (f *streakFixture) changeDestination(bucket string, n int) {
	f.set(func(s *offsite.Settings) { s.Bucket = bucket; s.KeyGeneration = n })
	f.u.SettingsChanged(f.settings)
}

// M2 and M3 hold for a save that lands while the mail is being sent: the mark is the
// streak's, not the destination's, so neither mail goes twice.
func TestAChangeOfDestinationDuringASendKeepsTheMark(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	f.fail()
	f.run()
	f.notify.during = func() { f.changeDestination("second-bucket", 2) }
	f.at(25 * time.Hour)
	f.run()
	f.notify.during = nil
	if s, ok := f.streak(); !ok || !s.Alerted {
		t.Fatalf("streak after a save during the alert = %+v, %v; want alerted", s, ok)
	}
	f.restart() // the file alone must carry the mark
	f.at(26 * time.Hour)
	f.run()
	if n, _ := f.notify.counts(); n != 1 {
		t.Errorf("alerts = %d, want 1", n)
	}

	f.heal()
	f.notify.during = func() { f.changeDestination("third-bucket", 3) }
	f.at(27 * time.Hour)
	f.run()
	f.notify.during = nil
	if s, ok := f.streak(); ok {
		t.Errorf("streak after a save during the accepted recovery = %+v, want it ended", s)
	}
	f.restart()
	f.at(28 * time.Hour)
	f.run()
	if _, rec := f.notify.counts(); rec != 1 {
		t.Errorf("recovery mails = %d, want 1", rec)
	}
}

// A Remove that lands while a mail is being sent wins: the run never puts the file back.
func TestARemoveDuringASendIsNotUndone(t *testing.T) {
	t.Parallel()
	for name, accept := range map[string]bool{"accepted": true, "refused": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newStreakFixture(t)
			f.fail()
			f.run()
			f.at(25 * time.Hour)
			f.notify.accept = accept
			f.notify.during = func() { f.u.SettingsChanged(offsite.Settings{}) }
			f.run()
			if s, ok := f.streak(); ok {
				t.Errorf("streak after a Remove during the alert = %+v, want none", s)
			}
		})
	}
	t.Run("recovery", func(t *testing.T) {
		t.Parallel()
		f := newStreakFixture(t)
		f.fail()
		f.run()
		f.at(25 * time.Hour)
		f.run()
		f.heal()
		f.notify.refuseRecovery = true // a refused one is what would be saved
		f.notify.during = func() { f.u.SettingsChanged(offsite.Settings{}) }
		f.at(26 * time.Hour)
		f.run()
		if s, ok := f.streak(); ok {
			t.Errorf("streak after a Remove during the recovery mail = %+v, want none", s)
		}
	})
}

// A Remove or a change of destination while the run itself is going: its failure is
// about a destination that is gone, so it starts no streak.
func TestARunThatOutlivesItsDestinationStartsNoStreak(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(f *streakFixture){
		"removed":  func(f *streakFixture) { f.u.SettingsChanged(offsite.Settings{}) },
		"replaced": func(f *streakFixture) { f.changeDestination("another-bucket", 2) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newStreakFixture(t)
			f.fail()
			f.remote.onList = func() { change(f) }
			f.run()
			if s, ok := f.streak(); ok {
				t.Errorf("streak = %+v, want none", s)
			}
		})
	}
}

// Each mail still goes once when the folder cannot be written, as on a full disk or a
// volume gone read-only.
func TestAnUnwritableFolderSendsEachMailOnce(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	f := newStreakFixture(t)
	f.fail()
	f.run()
	if err := os.Chmod(f.sdir, 0o500); err != nil { //nolint:gosec // a directory needs its execute bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.sdir, 0o700) }) //nolint:gosec // as above, so TempDir can clean up
	for h := 25; h < 28; h++ {
		f.at(time.Duration(h) * time.Hour)
		f.run()
	}
	if n, _ := f.notify.counts(); n != 1 {
		t.Errorf("alerts over three failing runs = %d, want 1", n)
	}
	f.heal()
	for h := 28; h < 31; h++ {
		f.at(time.Duration(h) * time.Hour)
		f.run()
	}
	if _, rec := f.notify.counts(); rec != 1 {
		t.Errorf("recovery mails over three good runs = %d, want 1", rec)
	}
}

// A start written while the clock was ahead counts from now, or the alert would wait
// for the real time to catch up.
func TestAStreakFromTheFutureCountsFromNow(t *testing.T) {
	t.Parallel()
	f := newStreakFixture(t)
	if err := SaveStreak(f.sdir, Streak{Since: f.now.Add(365 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	f.fail()
	f.run()
	if s, _ := f.streak(); !s.Since.Equal(f.now) {
		t.Fatalf("since = %v, want now, %v", s.Since, f.now)
	}
	f.at(24 * time.Hour)
	f.run()
	if n, _ := f.notify.counts(); n != 1 {
		t.Errorf("alerts a day later = %d, want 1", n)
	}
}
