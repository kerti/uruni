package backup

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/offsite"
)

// ADR-057 section 3: at boot only the off-site listing runs. It fills the status
// and /healthz's last_offsite_at from the bucket and uploads, refreshes and
// answers nothing; the first full run waits for the set minute.

// The boot listing reads what the bucket holds and stops: a dump the bucket lacks is
// not sent, and a copy gone stale is not refreshed, until a full run.
func TestTheBootListingFillsTheStatusAndUploadsNothing(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	missing := f.daily(1, "aaaaaaaaaaaa")
	held := f.daily(2, "bbbbbbbbbbbb") // the newest, so the one the refresh is about
	f.inBucketAt(held, 1, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
	f.clockAt(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)) // far past the 7-day refresh threshold

	f.runListing()

	if puts := f.remote.putKeys(); len(puts) != 0 {
		t.Fatalf("the boot listing uploaded %v, want nothing", puts)
	}
	st := f.u.Status()
	if want := jakartaTime(2026, 10, 2, 3, 0, 0); !st.LastOffsiteAt.Equal(want) {
		t.Errorf("LastOffsiteAt = %v, want %v, from the bucket's own listing", st.LastOffsiteAt, want)
	}
	if st.Running || st.Pending || st.Failure != nil {
		t.Errorf("status after the listing = %+v, want idle and well", st)
	}
	if !f.u.Held(held) || f.u.Held(missing) {
		t.Errorf("Held(%s) = %v, Held(%s) = %v, want the bucket's own copy only", held, f.u.Held(held), missing, f.u.Held(missing))
	}

	// The first full run, at the minute, sends the one the bucket lacks and refreshes the stale copy.
	f.run()
	if puts := f.remote.putKeys(); len(puts) != 2 || puts[0] != f.key(missing, 1) || puts[1] != f.key(held, 1) {
		t.Errorf("the full run after the listing uploaded %v, want the missing dump and the refresh", puts)
	}
}

// A press that is waiting for its answer is not answered by the boot listing and is not
// disturbed by it: its own tick's end is still on record, and the next full run answers.
func TestTheBootListingNeverAnswersAPress(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	f.inBucket(name, 1)

	f.press()
	f.pressTickEnded(TickResult{})
	f.runListing()
	if st := f.u.Status(); !st.Pending || st.Button != nil {
		t.Fatalf("after the listing the press is %+v, want it still pending and unanswered", st)
	}

	f.run()
	if st := f.u.Status(); st.Pending || st.Button == nil || st.Button.Kind != ResultNothingNew {
		t.Errorf("after the full run the press is %+v, want answered: nothing new", st)
	}
}

// A listing that fails is a failed run like any other: the status says so.
func TestAFailingBootListingIsAFailedRun(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.daily(1, "aaaaaaaaaaaa")
	f.remote.listErr = errors.New("connection refused")

	f.runListing()

	if st := f.u.Status(); st.Failure == nil {
		t.Errorf("status after a failed listing = %+v, want a failure", st)
	}
	if puts := f.remote.putKeys(); len(puts) != 0 {
		t.Errorf("uploads = %v, want none", puts)
	}
}

// Run answers ListAtBoot with the listing alone, and a press's tick ending afterwards
// signals a full run which then uploads and answers.
func TestRunListsAtBootThenUploadsWhenATickEnds(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")
	idle := func() bool { st := f.u.Status(); return !st.Running && !st.Pending }

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); f.u.Run(ctx) }()
	t.Cleanup(func() { cancel(); wg.Wait() })

	f.u.ListAtBoot()
	waitFor(t, func() bool { return f.remote.lists() == 1 && idle() }, "the boot listing")
	if puts := f.remote.putKeys(); len(puts) != 0 {
		t.Fatalf("uploaded at boot: %v", puts)
	}

	// A press during the wait: its own tick ends at once and signals the full run.
	f.press()
	f.pressTickEnded(TickResult{})
	waitFor(t, func() bool { st := f.u.Status(); return !st.Pending && st.Button != nil }, "the press's answer")
	if puts := f.remote.putKeys(); len(puts) != 1 || puts[0] != f.key(name, 1) {
		t.Errorf("uploads = %v, want the one dump the bucket lacked", puts)
	}
	if st := f.u.Status(); st.Button.Kind != ResultUploadedExisting {
		t.Errorf("button = %+v, want the existing dump sent", st.Button)
	}
}

// Signals that collapse into one are answered by the bigger run: a boot listing that
// had not started when a tick ended is a full run, never the listing alone.
func TestACollapsedBootSignalAndTickSignalMakeAFullRun(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	name := f.daily(1, "aaaaaaaaaaaa")

	f.u.ListAtBoot()
	f.u.AfterTick(TickResult{}) // a pass's tick ended before Run began

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); f.u.Run(ctx) }()
	t.Cleanup(func() { cancel(); wg.Wait() })

	waitFor(t, func() bool { return len(f.remote.putKeys()) == 1 }, "the full run's upload")
	if got := f.remote.putKeys()[0]; got != f.key(name, 1) {
		t.Errorf("uploaded %q, want %q", got, f.key(name, 1))
	}
	if f.remote.lists() != 1 {
		t.Errorf("listings = %d, want the one full run (the boot listing folded into it)", f.remote.lists())
	}
}

// With off-site backups not set up the boot listing does nothing at all.
func TestTheBootListingWithOffsiteOffDoesNothing(t *testing.T) {
	t.Parallel()
	f := newUpFixture(t)
	f.set(func(s *offsite.Settings) { *s = offsite.Settings{} })
	f.daily(1, "aaaaaaaaaaaa")

	f.runListing()

	if f.remote.lists() != 0 || len(f.remote.putKeys()) != 0 {
		t.Errorf("lists %d, uploads %v, want neither", f.remote.lists(), f.remote.putKeys())
	}
}
