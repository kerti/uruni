package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/store"
)

// POST /api/backups, "Cadangkan sekarang" (ADR-056): 201 with the new dump, 200 with
// the newest one, backup_write_failed when it could not be written; the same with or
// without off-site storage; the demo may press it.

// fakePresser is the scheduler's side of a press as the route sees it.
type fakePresser struct {
	mu      sync.Mutex
	out     backup.PressOutcome
	err     error
	calls   int
	armHook bool // whether the last call was given an onArm
}

func (p *fakePresser) Press(_ context.Context, onArm func(int)) (backup.PressOutcome, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.armHook = onArm != nil
	if onArm != nil {
		onArm(p.calls)
	}
	return p.out, p.err
}

func (p *fakePresser) snapshot() (calls int, armHook bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.armHook
}

func writeDumpFileOf(t *testing.T, dir string, when time.Time, kind backup.Kind, hash string) backup.DumpInfo {
	t.Helper()
	name := backup.BuildDumpName(when, kind, backup.FormatVersion, hash)
	if err := os.WriteFile(filepath.Join(dir, name), []byte("zip bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	dumps, err := backup.ListDumps(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dumps {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("%s is not listed", name)
	return backup.DumpInfo{}
}

func TestPressAnswers201WithTheNewDumpAnd200WithTheNewestOne(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	daily := writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindScheduled, "aaaaaaaaaaaa")

	// Nothing changed: 200 with the newest dump's entry, in the list's own shape.
	f.presser.out = backup.PressOutcome{Dump: daily}
	rec := f.do(http.MethodPost, "/api/backups", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST on an unchanged fund = %d %s, want 200", rec.Code, rec.Body.String())
	}
	got := decodeInto[backupListItem](t, rec)
	if got.Name != daily.Name || got.Kind != "scheduled" || !got.IsCurrentFormat || !got.CanRestore || got.SizeBytes != int64(len("zip bytes")) {
		t.Errorf("200 entry = %+v, want the newest dump", got)
	}

	// Changed: 201 with the manual dump written.
	manual := writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), backup.KindManual, "bbbbbbbbbbbb")
	f.presser.out = backup.PressOutcome{Dump: manual, Wrote: true}
	rec = f.do(http.MethodPost, "/api/backups", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST on a changed fund = %d %s, want 201", rec.Code, rec.Body.String())
	}
	got = decodeInto[backupListItem](t, rec)
	if got.Name != manual.Name || got.Kind != "manual" || got.TakenAt != "2026-12-15T09:00:00Z" {
		t.Errorf("201 entry = %+v, want the manual dump", got)
	}

	// The entry is the one GET /api/backups lists for that dump, field for field.
	list := decodeInto[backupListResponse](t, f.do(http.MethodGet, "/api/backups", nil)).Items
	var listed *backupListItem
	for i := range list {
		if list[i].Name == manual.Name {
			listed = &list[i]
		}
	}
	if listed == nil || *listed != got {
		t.Errorf("list entry %+v differs from the press's %+v", listed, got)
	}
}

// The answer is the same with or without off-site storage; only with it does a press that
// arms a tick mark itself pending on the uploader.
func TestPressMarksItselfPendingOnlyWhenOffsiteIsSetUp(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	dump := writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindScheduled, "aaaaaaaaaaaa")
	f.presser.out = backup.PressOutcome{Dump: dump}

	without := f.do(http.MethodPost, "/api/backups", nil)
	if _, hook := f.presser.snapshot(); hook || f.runner.pressCount() != 0 {
		t.Errorf("a press with no off-site was given an arm hook (%v) or marked pending (%d)", hook, f.runner.pressCount())
	}

	f.save(nil)
	with := f.do(http.MethodPost, "/api/backups", nil)
	if _, hook := f.presser.snapshot(); !hook || f.runner.pressCount() != 1 {
		t.Errorf("with off-site set up: arm hook %v, pending marks %d, want one", hook, f.runner.pressCount())
	}
	if without.Code != with.Code || without.Body.String() != with.Body.String() {
		t.Errorf("the answer differs with and without off-site:\n%d %s\n%d %s", without.Code, without.Body.String(), with.Code, with.Body.String())
	}
	assertNoSecret(t, "POST /api/backups", with)
}

// A dump that could not be written is its own error, and never the off-site failure line's.
func TestPressWhoseDumpCouldNotBeWrittenAnswersBackupWriteFailed(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.presser.err = errors.New("backup: not writing a manual dump: database disk image is malformed")
	f.presser.out = backup.PressOutcome{Err: f.presser.err}

	rec := f.do(http.MethodPost, "/api/backups", nil)

	if rec.Code != http.StatusInternalServerError || decodeError(t, rec).Code != "backup_write_failed" {
		t.Fatalf("POST = %d %s, want 500 backup_write_failed", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "malformed") {
		t.Errorf("the failure's own text reached the wire: %s", rec.Body.String())
	}
	if !strings.Contains(f.logs.String(), "backup press failed") {
		t.Errorf("the failure was not logged: %s", f.logs.String())
	}
}

func TestPressWithNoSchedulerAnswersBackupWriteFailed(t *testing.T) {
	t.Parallel()
	sqlDB := testStoreDB(t)
	r := New(Deps{Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(), Auth: auth.New(sqlDB), UploadsDir: t.TempDir(), BackupDir: t.TempDir()})
	reg := postRegister(t, r, "treasurer@example.org", "correct-horse-battery")
	req := httptest.NewRequest(http.MethodPost, "/api/backups", nil)
	req.AddCookie(requestCookie("session", sessionCookie(reg)))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || decodeError(t, rec).Code != "backup_write_failed" {
		t.Errorf("POST with no scheduler = %d %s, want 500 backup_write_failed", rec.Code, rec.Body.String())
	}
}

// If the client goes away the handler writes nothing; the tick is the scheduler's to finish.
func TestPressWhoseCallerLeftWritesNoAnswer(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	f.presser.err = context.Canceled
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/backups", nil).WithContext(ctx)
	req.AddCookie(requestCookie("session", f.cookie))
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Body.Len() != 0 {
		t.Errorf("answered a caller that was gone: %d %s", rec.Code, rec.Body.String())
	}
}

// writeDayDump writes the day's scheduled dump before the scheduler starts. A boot writes
// none (ADR-057 section 3: the first pass comes at the set minute), so what a test
// changes afterwards is a change since a dump that exists.
func writeDayDump(t *testing.T, sqlDB *sql.DB, uploadsDir, backupDir string) {
	t.Helper()
	if _, err := backup.WriteDump(context.Background(), sqlDB, uploadsDir, backupDir, backup.KindScheduled, time.Now()); err != nil {
		t.Fatalf("writing the day's dump: %v", err)
	}
}

// pressFixture is the router over a real database with the real Presses and a real
// scheduler loop behind it, as `serve` wires them.
func pressFixture(t *testing.T, demo bool) (r http.Handler, backupDir string) {
	t.Helper()
	r, backupDir, _, _ = pressFixtureHeld(t, demo, false)
	return r, backupDir
}

// pressFixtureHeld is pressFixture that, when held, keeps the scheduler loop inside the
// AfterTick of a first press tick (a priming press, which writes nothing and is not
// waited for) until release is called. Presses made meanwhile all
// arrive before any press tick has started, so they share one. presses lets a test see
// how many are waiting.
func pressFixtureHeld(t *testing.T, demo, held bool) (r http.Handler, backupDir string, presses *backup.Presses, release func()) {
	t.Helper()
	sqlDB := testStoreDB(t)
	backupDir = t.TempDir()
	uploadsDir := t.TempDir()
	presses = backup.NewPresses()
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release = func() { releaseOnce.Do(func() { close(gate) }) }
	if !held {
		release()
	}
	var gated atomic.Bool
	deps := Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) { return encoded == "stub:"+p, nil },
		)),
		UploadsDir: uploadsDir, BackupDir: backupDir, Backups: presses,
	}
	if demo {
		deps.Demo = &DemoLogin{Email: demoTestEmail, Password: demoTestPassword}
	}
	router := New(deps)
	reg := postRegister(t, router, demoTestEmail, demoTestPassword)
	if reg.Code != http.StatusCreated {
		t.Fatalf("POST /api/register = %d", reg.Code)
	}

	writeDayDump(t, sqlDB, uploadsDir, backupDir)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	inGate := make(chan struct{})
	go func() {
		backup.RunSchedulerWithHooks(ctx, sqlDB, uploadsDir, backupDir, testLogger(), backup.SchedulerHooks{Presses: presses, AfterTick: func(res backup.TickResult) {
			if res.Press && gated.CompareAndSwap(false, true) {
				close(inGate)
				<-gate
			}
		}})
		close(done)
	}()
	t.Cleanup(func() {
		release()
		cancel()
		<-done
	})
	if held {
		// The priming press: its tick ends inside the gate, so the loop is busy and every press
		// after it arrives before a press tick has started. Its caller leaves at once (a
		// cancelled context), so it is not among the presses waiting.
		primeCtx, leave := context.WithCancel(context.Background())
		go func() { _, _ = presses.Press(primeCtx, nil) }()
		select {
		case <-inGate:
		case <-time.After(10 * time.Second):
			t.Fatal("the priming press's tick never ended")
		}
		leave()
		deadline := time.Now().Add(5 * time.Second)
		for presses.Waiting() != 0 {
			if time.Now().After(deadline) {
				t.Fatal("the priming press never left")
			}
			time.Sleep(time.Millisecond)
		}
	}
	return withSessionCookie{Handler: router, token: sessionCookie(reg)}, backupDir, presses, release
}

// The demo allows the press (ADR-056): it can only ever write a local manual dump, and
// only when something changed, with three slots to bound it. The settings stay locked.
// Run through the real scheduler loop and Presses on a real database.
func TestTheDemoAllowsThePressAndItWritesALocalManualDump(t *testing.T) {
	t.Parallel()
	r, backupDir := pressFixture(t, true)

	// Nothing has changed since the day's dump: 200 with it, never the demo's refusal.
	rec := demoDo(r, http.MethodPost, "/api/backups", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/backups in the demo on an unchanged fund = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := decodeInto[backupListItem](t, rec); got.Kind != "scheduled" {
		t.Errorf("answered with %+v, want the scheduled dump", got)
	}

	setUpFund(t, r)
	rec = demoDo(r, http.MethodPost, "/api/backups", "", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/backups in the demo after a change = %d %s, want 201", rec.Code, rec.Body.String())
	}
	entry := decodeInto[backupListItem](t, rec)
	if entry.Kind != "manual" || !strings.Contains(entry.Name, "-manual-") {
		t.Fatalf("entry = %+v, want a manual dump", entry)
	}
	if _, err := os.Stat(filepath.Join(backupDir, entry.Name)); err != nil {
		t.Errorf("the dump is not on disk: %v", err)
	}
	again := demoDo(r, http.MethodPost, "/api/backups", "", "")
	if again.Code != http.StatusOK || decodeInto[backupListItem](t, again).Name != entry.Name {
		t.Errorf("a second press on the same fund = %d %s, want 200 with the same dump", again.Code, again.Body.String())
	}

	// The status is the blank 200 (never refused), and the settings' refusals stand.
	if rec := demoDo(r, http.MethodGet, "/api/offsite/status", "", ""); rec.Code != http.StatusOK {
		t.Errorf("GET /api/offsite/status in the demo = %d, want 200", rec.Code)
	}
	for _, c := range []struct{ method, path string }{{http.MethodPut, "/api/offsite"}, {http.MethodPost, "/api/offsite/remove"}, {http.MethodPost, "/api/offsite/test"}} {
		if rec := demoDo(r, c.method, c.path, "", "{}"); rec.Code != http.StatusForbidden || decodeError(t, rec).Code != "demo_offsite_locked" {
			t.Errorf("%s %s in the demo = %d %s, want 403 demo_offsite_locked", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
}

// Only the scheduler's goroutine writes a dump, so presses that all arrive before the
// press tick has started share it: one dump, 201 for every one of them, all naming the
// same dump. The loop is held in its startup tick until all four are waiting, so which
// tick each lands in does not depend on timing. Checked through HTTP on a real database.
func TestOverlappingPressesWriteOneDump(t *testing.T) {
	t.Parallel()
	r, backupDir, presses, release := pressFixtureHeld(t, false, true)
	setUpFund(t, r) // a change since the day's dump

	var wg sync.WaitGroup
	codes := make([]int, 4)
	names := make([]string, 4)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := demoDo(r, http.MethodPost, "/api/backups", "", "")
			codes[i] = rec.Code
			names[i] = decodeInto[backupListItem](t, rec).Name
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for presses.Waiting() != 4 {
		if time.Now().After(deadline) {
			t.Fatalf("waiting presses = %d, want 4", presses.Waiting())
		}
		time.Sleep(time.Millisecond)
	}
	release()
	wg.Wait()

	dumps, err := backup.ListDumps(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	var manual []string
	for _, d := range dumps {
		if d.Kind == backup.KindManual {
			manual = append(manual, d.Name)
		}
	}
	if len(manual) != 1 {
		t.Fatalf("manual dumps = %v, want exactly one for four presses that arrived before the tick", manual)
	}
	for i := range codes {
		if codes[i] != http.StatusCreated || names[i] != manual[0] {
			t.Errorf("press %d = %d %q, want 201 %q", i, codes[i], names[i], manual[0])
		}
	}
}

// A press that arrives while a press tick is running is not answered by that tick: it
// may have checked for changes before the newest entry. Here the tick is stopped after
// it has written (inside AfterTick, before the press is released), a change is made, and
// a second press arrives; it gets a tick of its own that writes the change, 201 with a
// second manual dump, never a false 200.
func TestAPressDuringARunningPressTickGetsATickOfItsOwn(t *testing.T) {
	t.Parallel()
	sqlDB := testStoreDB(t)
	backupDir, uploadsDir := t.TempDir(), t.TempDir()
	presses := backup.NewPresses()
	deps := Deps{
		Assets: testAssets(), Build: testBuild, Ledger: ledger.New(sqlDB), Queries: store.New(sqlDB), DB: sqlDB, Logger: testLogger(),
		Auth: auth.New(sqlDB, auth.WithPasswordFuncs(
			func(p string) (string, error) { return "stub:" + p, nil },
			func(p, encoded string) (bool, error) { return encoded == "stub:"+p, nil },
		)),
		UploadsDir: uploadsDir, BackupDir: backupDir, Backups: presses,
	}
	router := New(deps)
	reg := postRegister(t, router, demoTestEmail, demoTestPassword)
	if reg.Code != http.StatusCreated {
		t.Fatalf("POST /api/register = %d", reg.Code)
	}
	writeDayDump(t, sqlDB, uploadsDir, backupDir)
	r := withSessionCookie{Handler: router, token: sessionCookie(reg)}

	inAfter := make(chan struct{}, 4)
	gate := make(chan struct{}, 4)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		backup.RunSchedulerWithHooks(ctx, sqlDB, uploadsDir, backupDir, testLogger(), backup.SchedulerHooks{Presses: presses, AfterTick: func(res backup.TickResult) {
			if res.Press {
				inAfter <- struct{}{}
				<-gate
			}
		}})
		close(done)
	}()
	t.Cleanup(func() {
		gate <- struct{}{}
		gate <- struct{}{}
		cancel()
		<-done
	})
	setup := setUpFund(t, r) // a change since the day's dump

	type answer struct {
		code int
		name string
	}
	first := make(chan answer, 1)
	go func() {
		rec := demoDo(r, http.MethodPost, "/api/backups", "", "")
		first <- answer{rec.Code, decodeInto[backupListItem](t, rec).Name}
	}()
	select {
	case <-inAfter: // the first press tick has run and is not yet released: it is running
	case <-time.After(10 * time.Second):
		t.Fatal("the first press tick never ran")
	}

	// An entry the first tick did not see.
	if rec := postTransaction(t, r, transactionRequest{
		AccountID: setup.CashAccountID(t), PurposeID: setup.MainPurposeID,
		Direction: "in", Amount: 150_000, OccurredOn: "2026-08-01",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/transactions = %d (body: %s)", rec.Code, rec.Body.String())
	}
	second := make(chan answer, 1)
	go func() {
		rec := demoDo(r, http.MethodPost, "/api/backups", "", "")
		second <- answer{rec.Code, decodeInto[backupListItem](t, rec).Name}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for presses.Waiting() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("waiting presses = %d, want 2 (the second press must not join the running tick)", presses.Waiting())
		}
		time.Sleep(time.Millisecond)
	}
	gate <- struct{}{} // the first tick's end
	a1 := <-first
	if a1.code != http.StatusCreated {
		t.Fatalf("first press = %d, want 201", a1.code)
	}
	select {
	case <-inAfter:
	case <-time.After(10 * time.Second):
		t.Fatal("the second press never got a tick of its own")
	}
	gate <- struct{}{}
	a2 := <-second
	if a2.code != http.StatusCreated || a2.name == a1.name {
		t.Errorf("second press = %d %q, want 201 with a dump of its own (first: %q)", a2.code, a2.name, a1.name)
	}
	n := 0
	dumps, err := backup.ListDumps(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dumps {
		if d.Kind == backup.KindManual {
			n++
		}
	}
	if n != 2 {
		t.Errorf("manual dumps = %d, want 2", n)
	}
}

func TestBackupListLocation(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	held := writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindScheduled, "aaaaaaaaaaaa")
	notHeld := writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC), backup.KindManual, "bbbbbbbbbbbb")
	pre := writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC), backup.KindPreRestore, "cccccccccccc")
	// The uploader's set is empty for a dump held only under an older generation, and
	// before the first listing after a restart: both read as "not held" here.
	f.runner.held = map[string]bool{held.Name: true, pre.Name: true}

	locations := func() map[string]string {
		out := map[string]string{}
		for _, it := range decodeInto[backupListResponse](t, f.do(http.MethodGet, "/api/backups", nil)).Items {
			out[it.Name] = it.Location
		}
		return out
	}

	// Off-site not set up: every row is "server", whatever the uploader remembers.
	for name, loc := range locations() {
		if loc != "server" {
			t.Errorf("off-site off: %s location = %q, want server", name, loc)
		}
	}

	f.save(nil)
	got := locations()
	if got[held.Name] != "server_and_offsite" {
		t.Errorf("held dump location = %q, want server_and_offsite", got[held.Name])
	}
	if got[notHeld.Name] != "server" {
		t.Errorf("dump not held location = %q, want server", got[notHeld.Name])
	}
	if got[pre.Name] != "server" {
		t.Errorf("pre-restore dump location = %q, want server even when the set names it", got[pre.Name])
	}

	// After a restart, or a destination change, the uploader's set is empty.
	f.runner.mu.Lock()
	f.runner.held = nil
	f.runner.mu.Unlock()
	if got := locations(); got[held.Name] != "server" {
		t.Errorf("after the set was dropped location = %q, want server", got[held.Name])
	}
}

// GET /api/backups' offsite_state (ADR-057 section 6): needs_attention when the settings
// file cannot be used, not_set with none, failing when the uploader's status for the
// current destination holds a failure, otherwise set. Before any run, and right after a
// settings change, the status is blank, so it is set.
func TestBackupListOffsiteState(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	state := func() string {
		rec := f.do(http.MethodGet, "/api/backups", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/backups = %d %s", rec.Code, rec.Body.String())
		}
		return decodeInto[backupListResponse](t, rec).OffsiteState
	}

	if got := state(); got != "not_set" {
		t.Errorf("nothing saved: offsite_state = %q, want not_set", got)
	}

	f.save(nil)
	if got := state(); got != "set" {
		t.Errorf("saved, no run yet: offsite_state = %q, want set", got)
	}

	at := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	f.runner.mu.Lock()
	f.runner.status = backup.OffsiteStatus{Failure: &backup.OffsiteFailure{Category: "cannot_connect", Since: at, At: at}}
	f.runner.mu.Unlock()
	if got := state(); got != "failing" {
		t.Errorf("a failure on the current destination: offsite_state = %q, want failing", got)
	}

	// A settings file that cannot be read says needs_attention, failure or not.
	path := filepath.Join(f.dir, offsite.SettingsFileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o700); err != nil { // a directory where the file belongs: EISDIR
		t.Fatal(err)
	}
	if got := state(); got != "needs_attention" {
		t.Errorf("an unreadable settings file: offsite_state = %q, want needs_attention", got)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "needs_attention" {
		t.Errorf("an unusable settings file: offsite_state = %q, want needs_attention", got)
	}
}

// last_backup_at is the taken_at of the newest scheduled or manual dump, never a pre-restore
// one, and absent (not null) when there is none. Every taken_at is UTC with whole seconds.
func TestBackupListLastBackupAt(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	raw := func() map[string]any {
		var m map[string]any
		rec := f.do(http.MethodGet, "/api/backups", nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("decoding %s: %v", rec.Body.String(), err)
		}
		return m
	}

	if _, ok := raw()["last_backup_at"]; ok {
		t.Error("no dumps: last_backup_at is present, want it left out")
	}
	// Only a pre-restore dump: still none.
	writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC), backup.KindPreRestore, "cccccccccccc")
	if _, ok := raw()["last_backup_at"]; ok {
		t.Error("only a pre-restore dump: last_backup_at is present, want it left out")
	}
	writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC), backup.KindScheduled, "aaaaaaaaaaaa")
	writeDumpFileOf(t, f.backupDir, time.Date(2026, 12, 16, 9, 30, 15, 0, time.UTC), backup.KindManual, "bbbbbbbbbbbb")
	if got := raw()["last_backup_at"]; got != "2026-12-16T09:30:15Z" {
		t.Errorf("last_backup_at = %v, want the manual dump's taken_at, newer than the scheduled one and older than the pre-restore", got)
	}
}

// Every taken_at has the one fixed form, whatever zone the name was stamped in: UTC, whole
// seconds, a literal Z. An old name's instant is read in its own zone first.
func TestWireTimeIsUTCWholeSecondsWithZ(t *testing.T) {
	t.Parallel()
	wib := time.FixedZone("WIB", 7*3600)
	for _, tc := range []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 12, 24, 1, 2, 3, 0, time.UTC), "2026-12-24T01:02:03Z"},
		{time.Date(2026, 12, 24, 8, 2, 3, 0, wib), "2026-12-24T01:02:03Z"},
		{time.Date(2026, 12, 24, 1, 2, 3, 999_999_999, time.UTC), "2026-12-24T01:02:03Z"},
		{time.Date(2026, 12, 24, 0, 30, 0, 0, wib), "2026-12-23T17:30:00Z"},
	} {
		if got := wireTime(tc.in); got != tc.want {
			t.Errorf("wireTime(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A list row for an old name (a WITA-stamped "daily" from before ADR-057) says the kind the
// wire now uses and its instant in UTC; nothing of the old shape (date, at) is left.
func TestBackupListReadsAnOldNameAsTheNewWireShape(t *testing.T) {
	t.Parallel()
	f := newOffsiteFixture(t, false)
	const old = "uruni-20261001-233000-utc8-daily-fv3-aaaaaaaaaaaa.zip"
	if err := os.WriteFile(filepath.Join(f.backupDir, old), []byte("zip bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/api/backups", nil).Body.String()
	want := `{"items":[{"name":"` + old + `","kind":"scheduled","taken_at":"2026-10-01T15:30:00Z","format_version":3,"size_bytes":9,"location":"server","is_current_format":true,"can_restore":true}],"offsite_state":"not_set","last_backup_at":"2026-10-01T15:30:00Z"}`
	if strings.TrimSpace(body) != want {
		t.Errorf("GET /api/backups =\n%s\nwant\n%s", strings.TrimSpace(body), want)
	}
}
