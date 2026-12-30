package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/uruni/internal/auth"
)

// shiftClock is the real time moved ahead by what a test advances it, for a test that
// also meets the real clock (file dates, sessions). A test that needs exact waits
// uses fakeClock.
type shiftClock struct{ ahead atomic.Int64 }

func (c *shiftClock) now() time.Time { return time.Now().Add(time.Duration(c.ahead.Load())) }

func (c *shiftClock) advance(d time.Duration) { c.ahead.Add(int64(d)) }

const waitingUser = int64(1)

func wrongTry() error { return auth.ErrWrongCurrentPassword }

func rightTry() error { return nil }

// wantChecked is a try that must reach the password.
func wantChecked(t *testing.T, p *passwordWaits, user int64, check func() error) {
	t.Helper()
	ran := false
	if left, err := p.try(context.Background(), user, func() error { ran = true; return check() }); !ran {
		t.Fatalf("the password was not checked: %s left, %v", left, err)
	}
}

// wantLeft is a try that must be refused unchecked with exactly left to go.
func wantLeft(t *testing.T, p *passwordWaits, user int64, left time.Duration) {
	t.Helper()
	got, err := p.try(context.Background(), user, func() error { t.Error("a try during the wait was checked"); return nil })
	if got != left || err != nil {
		t.Fatalf("wait left = %s, %v, want %s", got, err, left)
	}
}

func TestTheWaitDoublesUpToFiveMinutesAndNeverLocks(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	p := newPasswordWaits(clk.now)
	for i, want := range []time.Duration{
		1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second,
		64 * time.Second, 128 * time.Second, 256 * time.Second, 5 * time.Minute, 5 * time.Minute, 5 * time.Minute,
	} {
		wantChecked(t, p, waitingUser, wrongTry)
		wantLeft(t, p, waitingUser, want)
		// A refused try does not lengthen the wait, and it holds to its last moment.
		clk.advance(want - time.Millisecond)
		wantLeft(t, p, waitingUser, time.Millisecond)
		clk.advance(time.Millisecond)
		if t.Failed() {
			t.Fatalf("at wrong try %d", i+1)
		}
	}
	wantChecked(t, p, waitingUser, rightTry)
}

func TestAnyNumberOfWrongTriesKeepsTheLongestWait(t *testing.T) {
	t.Parallel()
	if got := passwordWaitAfter(1 << 30); got != passwordWaitMax {
		t.Errorf("wait = %s, want %s", got, passwordWaitMax)
	}
}

func TestTheRightPasswordClearsTheCount(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	p := newPasswordWaits(clk.now)
	for range 5 {
		wantChecked(t, p, waitingUser, wrongTry)
		clk.advance(passwordWaitMax)
	}
	wantChecked(t, p, waitingUser, rightTry)
	wantChecked(t, p, waitingUser, wrongTry)
	wantLeft(t, p, waitingUser, passwordWaitFirst)
}

func TestTheCountIsForgottenAfterADayAndNotBefore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		quiet, want time.Duration
	}{
		{passwordWaitForget - time.Second, 8 * time.Second},
		{passwordWaitForget, passwordWaitFirst},
	} {
		clk := newFakeClock()
		p := newPasswordWaits(clk.now)
		wantChecked(t, p, waitingUser, wrongTry)
		clk.advance(time.Minute)
		wantChecked(t, p, waitingUser, wrongTry)
		clk.advance(time.Minute)
		wantChecked(t, p, waitingUser, wrongTry)
		clk.advance(c.quiet)
		wantChecked(t, p, waitingUser, wrongTry)
		wantLeft(t, p, waitingUser, c.want)
	}
}

func TestAnotherFailureIsNoWrongTry(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	p := newPasswordWaits(clk.now)
	wantChecked(t, p, waitingUser, wrongTry)
	clk.advance(passwordWaitFirst)
	broken := errors.New("the database is gone")
	for range 3 {
		if left, err := p.try(context.Background(), waitingUser, func() error { return broken }); left != 0 || !errors.Is(err, broken) {
			t.Fatalf("try = %s, %v, want the check's own error", left, err)
		}
	}
	// Neither counted nor cleared: the next wrong one is the second.
	wantChecked(t, p, waitingUser, wrongTry)
	wantLeft(t, p, waitingUser, 2*time.Second)
}

func TestOneUsersWaitIsNotAnothers(t *testing.T) {
	t.Parallel()
	p := newPasswordWaits(newFakeClock().now)
	wantChecked(t, p, waitingUser, wrongTry)
	wantChecked(t, p, waitingUser+1, rightTry)
	wantLeft(t, p, waitingUser, passwordWaitFirst)
}

// Many at once buy one check: each waits its turn, and the first wrong one has the
// rest refused.
func TestTriesSentTogetherAreCheckedOneAtATime(t *testing.T) {
	t.Parallel()
	p := newPasswordWaits(newFakeClock().now)
	var checked, refused atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	const together = 50
	for range together {
		wg.Go(func() {
			<-start
			left, err := p.try(context.Background(), waitingUser, func() error { checked.Add(1); return wrongTry() })
			if left > 0 && err == nil {
				refused.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if checked.Load() != 1 || refused.Load() != together-1 {
		t.Errorf("checked %d, refused %d, want 1 and %d", checked.Load(), refused.Load(), together-1)
	}
}

func TestATryWhoseRequestEndsWhileItQueuesIsNotChecked(t *testing.T) {
	t.Parallel()
	p := newPasswordWaits(newFakeClock().now)
	holding, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.try(context.Background(), waitingUser, func() error { close(holding); <-release; return nil })
	}()
	<-holding
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.try(ctx, waitingUser, func() error { t.Error("checked"); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	close(release)
	<-done
	wantChecked(t, p, waitingUser, rightTry)
}

// Through a route: the refusal says how long is left, in whole seconds, and the wait
// is the user's from every network.
func TestTheRefusalSaysHowLongToWaitOnEveryNetwork(t *testing.T) {
	t.Parallel()
	e := newUserEnv(t)
	guess := func(ip, current string) *httptest.ResponseRecorder {
		return e.changePasswordFrom(t, ip, e.a, "a-brand-new-secret", current)
	}
	for i, want := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256, 300, 300} {
		e.wantStatus(t, guess(fmt.Sprintf("198.51.100.%d", i+1), "not-the-password"), http.StatusForbidden, "wrong_current_password")
		e.clk.advance(300 * time.Millisecond)
		rec := guess(fmt.Sprintf("203.0.113.%d", i+100), userPassword)
		e.wantStatus(t, rec, http.StatusTooManyRequests, "too_many_requests")
		if got := rec.Header().Get("Retry-After"); got != strconv.Itoa(want) {
			t.Errorf("Retry-After after wrong try %d = %q, want %d", i+1, got, want)
		}
		e.clk.advance(time.Duration(want) * time.Second)
	}
	e.wantStatus(t, guess("203.0.113.200", userPassword), http.StatusNoContent, "")
}
