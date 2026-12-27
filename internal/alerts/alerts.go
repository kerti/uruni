// Package alerts sends the four alert mails ADR-058 section 3 names: a restore was
// done, a restore was undone, off-site backups have been failing for 24h, and they
// recovered. It also words the two mails of backups by mail, which
// internal/backupmail sends: the catalog is one. It builds each mail from the server-side copy catalog (copy.go) and the
// one layout (internal/email), and sends it through the Mailer, best effort: a send
// that fails is logged by its code and never fails what caused it.
//
// What a mail carries is an instant, a backup's date and kind, and a failure
// category, nothing of the fund's data (M13). It links only to a page of the app,
// built from the configured public address and never from a request, with no token.
package alerts

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kerti/uruni/internal/email"
	"github.com/kerti/uruni/internal/store"
	"github.com/kerti/uruni/internal/tz"
)

// defaultBatchTimeout bounds one alert's whole batch of sends when the caller's
// context carries no deadline: a few recipients at the mailer's own 30s each.
const defaultBatchTimeout = 2 * time.Minute

// Config is everything an Alerter needs from outside.
type Config struct {
	// Mailer sends. Mail is off when Enabled is false, whatever this is.
	Mailer email.Mailer
	// Enabled is whether this instance relays mail (URUNI_SMTP_HOST set, not the
	// demo). Off, every method returns having sent nothing and touched nothing.
	Enabled bool
	// Queries reads the recipients and the fund's zone.
	Queries store.Querier
	// BaseURL is URUNI_BASE_URL, no trailing slash. Empty: no mail carries a link.
	BaseURL string
	Logger  *slog.Logger
}

// Alerter sends the alerts. The zero value and a nil *Alerter are both mail off.
type Alerter struct {
	cfg Config
	wg  sync.WaitGroup
}

// New builds an Alerter. It starts nothing.
func New(cfg Config) *Alerter {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Alerter{cfg: cfg}
}

// Enabled reports whether alerts can be sent at all. Safe on a nil Alerter.
func (a *Alerter) Enabled() bool {
	return a != nil && a.cfg.Enabled && a.cfg.Mailer != nil && a.cfg.Queries != nil
}

// Detach runs fn on its own goroutine with a context that outlives the request
// that asked, bounded by the batch timeout, and returns at once. It is how a restore
// sends its alert without holding the HTTP response for a slow relay: the restore
// already committed, and nothing in the answer depends on the mail. A no-op with mail
// off. Wait joins whatever is in flight.
func (a *Alerter) Detach(parent context.Context, fn func(ctx context.Context)) {
	if !a.Enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), defaultBatchTimeout)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer cancel()
		defer func() {
			if v := recover(); v != nil {
				// A panic value built by the program could hold data; the type is enough.
				a.cfg.Logger.Error("an alert mail panicked")
			}
		}()
		fn(ctx)
	}()
}

// Wait blocks until every Detach has finished.
func (a *Alerter) Wait() {
	if a != nil {
		a.wg.Wait()
	}
}

// Recipients is the address of every login, as it stands now. The restore routes
// ask it BEFORE a restore as well as after (RestoreDone.Also). An in-app restore keeps
// the live login (ADR-012), so today both lists match; reading the one from before
// keeps the tripwire on the people who held the account should a restore path ever
// replace logins.
func (a *Alerter) Recipients(ctx context.Context) []string {
	if !a.Enabled() {
		return nil
	}
	rows, err := a.cfg.Queries.ListAlertRecipients(ctx)
	if err != nil {
		a.cfg.Logger.Warn("alert recipients could not be read", "error", err)
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Email)
	}
	return out
}

// RestoreDone is the "restored" alert's input.
type RestoreDone struct {
	// At is the restore's instant.
	At time.Time
	// Kind is where the backup came from. BackupAt is the instant a stored dump was
	// taken (its name's), BackupDay the day of an uploaded file's newest record
	// ("YYYY-MM-DD", in the file's own zone); at most one is set, and with neither the
	// mail names the kind alone.
	Kind      BackupKind
	BackupAt  time.Time
	BackupDay string
	By        Actor
	// Also are addresses to tell besides the logins as they stand after the restore:
	// the logins before it.
	Also []string
}

// RestoreDone sends the restore alert to every login, whatever its alerts switch
// (the tripwire, ADR-058 section 3). It returns how many sends were accepted.
func (a *Alerter) RestoreDone(ctx context.Context, ev RestoreDone) int {
	if !a.Enabled() {
		return 0
	}
	loc, label := a.zone(ctx)
	var date string
	if !ev.BackupAt.IsZero() {
		date = longDate(ev.BackupAt.In(loc))
	} else if d, ok := longDateISO(ev.BackupDay); ok {
		date = d
	}
	parts := []string{date, kindWords[ev.Kind]}
	if ev.Kind == KindUpload {
		parts = []string{kindWords[KindUpload], ""}
		if date != "" {
			parts[1] = uploadDated + date
		}
	}
	var backupLine string
	for _, part := range parts {
		if part == "" {
			continue
		}
		if backupLine != "" {
			backupLine += ", "
		}
		backupLine += part
	}
	content := restoreDoneContent(instant(ev.At.In(loc), label), backupLine, ev.By, a.link("/"))
	return a.sendAll(ctx, "restore_done", subjectRestoreDone, content, a.everyone(ctx, ev.Also))
}

// RestoreUndone sends the undo alert, always, like RestoreDone. restoredAt is the
// restore that was undone.
func (a *Alerter) RestoreUndone(ctx context.Context, at, restoredAt time.Time, also []string) int {
	if !a.Enabled() {
		return 0
	}
	loc, label := a.zone(ctx)
	on := ""
	if !restoredAt.IsZero() {
		on = longDate(restoredAt.In(loc))
	}
	content := restoreUndoneContent(instant(at.In(loc), label), on, a.link("/"))
	return a.sendAll(ctx, "restore_undone", subjectRestoreUndone, content, a.everyone(ctx, also))
}

// OffsiteFailing sends the "off-site has been failing" alert to every login whose
// alerts switch is on, and reports whether at least one send was accepted: the
// streak counts as alerted then, and a recipient that failed beside one that
// succeeded is logged, not retried (M3). With no recipient, or none accepted, it is
// false and the next pass tries again. category is an offsite.Category's text.
func (a *Alerter) OffsiteFailing(ctx context.Context, since time.Time, category string) bool {
	if !a.Enabled() {
		return false
	}
	to, err := a.alertSubscribers(ctx)
	if err != nil || len(to) == 0 {
		return false
	}
	loc, label := a.zone(ctx)
	content := offsiteFailingContent(instant(since.In(loc), label), category, a.link("/settings/offsite"))
	return a.sendAll(ctx, "offsite_failing", subjectOffsiteFailing, content, to) > 0
}

// OffsiteRecovered sends the recovery mail to the logins whose alerts switch is on,
// and reports whether it is done with: true once a send was accepted, or when no one
// has the switch on (nothing is owed then); false with mail off, every send refused
// or the logins unreadable (which is not "no one"), so the uploader tries again at the next good run (M3, which the
// maintainer applied to the recovery mail on #1013).
func (a *Alerter) OffsiteRecovered(ctx context.Context, at time.Time) bool {
	if !a.Enabled() {
		return false
	}
	to, err := a.alertSubscribers(ctx)
	if err != nil {
		return false
	}
	if len(to) == 0 {
		return true
	}
	loc, label := a.zone(ctx)
	return a.sendAll(ctx, "offsite_recovered", subjectOffsiteBack, offsiteRecoveredContent(instant(at.In(loc), label)), to) > 0
}

// alertSubscribers is the logins whose alerts switch is on. An error is logged here.
func (a *Alerter) alertSubscribers(ctx context.Context) ([]string, error) {
	rows, err := a.cfg.Queries.ListAlertRecipients(ctx)
	if err != nil {
		a.cfg.Logger.Warn("alert recipients could not be read", "error", err)
		return nil, err
	}
	var out []string
	for _, r := range rows {
		if r.BackupAlerts != 0 {
			out = append(out, r.Email)
		}
	}
	return out, nil
}

// everyone is the logins now plus also, each address once (compared without regard
// to case, as the user table does).
func (a *Alerter) everyone(ctx context.Context, also []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range append(a.Recipients(ctx), also...) {
		k := strings.ToLower(strings.TrimSpace(e))
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	return out
}

// sendAll sends one mail per address and returns how many the relay accepted. A
// failure is logged by the alert's name and the mailer's code, never the address or
// the relay's words.
func (a *Alerter) sendAll(ctx context.Context, name, subject string, content email.Content, to []string) int {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultBatchTimeout)
		defer cancel()
	}
	accepted := 0
	for _, addr := range to {
		msg, err := email.Compose(addr, subject, content)
		if err == nil {
			err = a.cfg.Mailer.Send(ctx, msg)
		}
		if err != nil {
			a.cfg.Logger.Warn("an alert mail was not sent", "alert", name, "code", string(email.CodeOf(err)))
			continue
		}
		accepted++
	}
	if len(to) == 0 {
		a.cfg.Logger.Warn("an alert mail had no one to go to", "alert", name)
	}
	return accepted
}

// BackupNote is what a mail that carries a backup, or stands in for one, says
// about it (ADR-058 section 4).
type BackupNote struct {
	// TakenAt is the instant the dump was taken (its name's), Kind what wrote it.
	TakenAt time.Time
	Kind    BackupKind
	// Size is the encrypted file's, in bytes.
	Size int64
	// TooBig is the mail with no file: the encrypted backup is over the limit.
	TooBig bool
}

// BackupMail is the mail to `to` for n, with no attachment: the caller adds the
// file. It sends nothing. The instant is read in the fund's zone, and the link is
// the Cadangan page.
func (a *Alerter) BackupMail(ctx context.Context, to string, n BackupNote) (email.Message, error) {
	loc, label := a.zone(ctx)
	created, link := instant(n.TakenAt.In(loc), label), a.link("/settings/backup")
	if n.TooBig {
		return email.Compose(to, subjectBackupTooBig, backupTooBigContent(created, n.Kind, n.Size, link))
	}
	return email.Compose(to, subjectBackup, backupContent(created, n.Kind, n.Size, link))
}

// zone is the fund's zone and its label, read as the report reads it: the one fund
// (the first row, v1 is one fund per instance). With no fund yet, or a zone that will
// not load, it is tz.Default, and the label in every instant says which zone was used.
func (a *Alerter) zone(ctx context.Context) (*time.Location, string) {
	name := tz.Default
	funds, err := a.cfg.Queries.ListFunds(ctx)
	switch {
	case err != nil:
		a.cfg.Logger.Warn("the fund's time zone could not be read for an alert mail", "error", err)
	case len(funds) > 0:
		name = funds[0].TimeZone
	}
	loc, err := tz.Load(name)
	if err != nil {
		a.cfg.Logger.Warn("the fund's time zone is unusable for an alert mail", "error", err)
		name = tz.Default
		loc, _ = tz.Load(name)
	}
	return loc, zoneLabels[name]
}

// link is BaseURL + path, or "" when the instance has no public address.
func (a *Alerter) link(path string) string {
	if a.cfg.BaseURL == "" {
		return ""
	}
	return a.cfg.BaseURL + path
}
