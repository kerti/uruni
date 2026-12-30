package http

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/kerti/uruni/internal/auth"
)

// The wait after a wrong current password (ADR-066). It starts at the first and
// doubles with each wrong try up to the longest; there is no lockout.
//
// passwordWaitForget is a day so that it outlasts a pause: were the count dropped
// soon after the longest wait, a guesser who stops early and starts over would get
// several times as many tries a day.
const (
	passwordWaitFirst  = time.Second
	passwordWaitMax    = 5 * time.Minute
	passwordWaitForget = 24 * time.Hour
)

// passwordWaits counts wrong current passwords per user, whatever network or device
// they come from: whoever is asked already holds a session, so an address says
// nothing about them. The login's limits (rate_limiter.go) are separate.
//
// In memory. It holds at most one entry per account, so nothing sweeps it.
type passwordWaits struct {
	mu    sync.Mutex
	users map[int64]*passwordWait
	now   func() time.Time
}

type passwordWait struct {
	// turn is held while a try is checked, so a user's tries are checked one at a
	// time and each sees what the one before it cost.
	turn chan struct{}

	// Guarded by passwordWaits.mu.
	wrong     int
	lastWrong time.Time
	until     time.Time
}

func newPasswordWaits(now func() time.Time) *passwordWaits {
	return &passwordWaits{users: make(map[int64]*passwordWait), now: now}
}

// try runs check, which looks at userID's current password, unless an earlier wrong
// one still has the user waiting: then check does not run and try returns how long is
// left. auth.ErrWrongCurrentPassword from check counts as a wrong try, nil clears the
// count, and any other error says nothing about the password and leaves it alone.
func (p *passwordWaits) try(ctx context.Context, userID int64, check func() error) (time.Duration, error) {
	u := p.user(userID)
	// Before queueing, so that someone who has to wait is told at once.
	if left := p.left(u); left > 0 {
		return left, nil
	}
	select {
	case u.turn <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	defer func() { <-u.turn }()
	// Again, now that the try before this one has had its answer.
	if left := p.left(u); left > 0 {
		return left, nil
	}

	err := check()
	switch {
	case err == nil:
		p.clear(u)
	case errors.Is(err, auth.ErrWrongCurrentPassword):
		p.count(u)
	}
	return 0, err
}

func (p *passwordWaits) user(id int64) *passwordWait {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.users[id]
	if !ok {
		u = &passwordWait{turn: make(chan struct{}, 1)}
		p.users[id] = u
	}
	return u
}

func (p *passwordWaits) left(u *passwordWait) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return max(0, u.until.Sub(p.now()))
}

func (p *passwordWaits) clear(u *passwordWait) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u.wrong, u.lastWrong, u.until = 0, time.Time{}, time.Time{}
}

func (p *passwordWaits) count(u *passwordWait) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if now.Sub(u.lastWrong) >= passwordWaitForget {
		u.wrong = 0
	}
	u.wrong++
	u.lastWrong = now
	u.until = now.Add(passwordWaitAfter(u.wrong))
}

// passwordWaitAfter is the wait the nth wrong try in a row starts. It stops doubling
// at the longest, so no count overflows it.
func passwordWaitAfter(n int) time.Duration {
	wait := passwordWaitFirst
	for ; n > 1 && wait < passwordWaitMax; n-- {
		wait *= 2
	}
	return min(wait, passwordWaitMax)
}

// tryCurrentPassword is the one way a signed-in request gets its current password
// checked: the wait, the security events and the answer to every failure. It answers
// and returns false unless check returned nil.
func (a *api) tryCurrentPassword(w http.ResponseWriter, r *http.Request, refusedEvent string, userID int64, check func() error) bool {
	wait, err := a.passwordWaits.try(r.Context(), userID, check)
	if wait > 0 {
		a.securityEvent(r, slog.LevelWarn, refusedEvent, "reason", "waiting")
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		writeAPIError(w, http.StatusTooManyRequests, "too_many_requests", "Too many attempts. Try again later.")
		return false
	}
	if err != nil {
		if errors.Is(err, auth.ErrWrongCurrentPassword) {
			a.securityEvent(r, slog.LevelWarn, refusedEvent, "reason", "wrong_password")
		}
		writeError(w, a.log(r), err)
		return false
	}
	return true
}
