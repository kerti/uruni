// Package http wires the server's routes. One origin serves everything: the
// JSON API under /api, the server-rendered public report under /report, and the
// React SPA everywhere else (ADR-001).
//
// chi replaces stdlib http.ServeMux (ADR-021): the API wants route groups and
// middleware (one /api mount for session middleware, request logging, panic
// recovery) that stdlib routing would make us hand-roll.
package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kerti/uruni"
	"github.com/kerti/uruni/internal/alerts"
	"github.com/kerti/uruni/internal/auth"
	"github.com/kerti/uruni/internal/backup"
	"github.com/kerti/uruni/internal/ledger"
	"github.com/kerti/uruni/internal/offsite"
	"github.com/kerti/uruni/internal/store"
)

// Build identifies the running binary. It is a struct because two adjacent
// strings are easily passed in the wrong order, and the version is an operator
// contract (ADR-018).
type Build struct {
	Version string
	Commit  string
}

// Go's mime table has no .webmanifest entry, so http.FileServerFS sniffs the
// PWA manifest as text/plain and browsers may refuse it (ADR-008). Registering
// it here keeps the file server the one thing that decides content types.
func init() {
	if err := mime.AddExtensionType(".webmanifest", "application/manifest+json"); err != nil {
		panic("registering the .webmanifest mime type: " + err.Error())
	}
}

// Deps is everything New wires the router from.
type Deps struct {
	// Assets is the embedded SPA the fallback route serves.
	Assets fs.FS
	// Build is what /healthz reports, so which binary is live can be read over
	// HTTP.
	Build Build

	// Ledger and Queries are both passed: store.Queries is a stateless wrapper
	// over the shared *sql.DB (ADR-004's single connection), so a second
	// store.New(sqlDB) beside ledger.New(sqlDB) costs nothing and avoids a
	// Querier accessor on ADR-027's boundary. Reads that are one SELECT call
	// Queries; every write calls Ledger.
	Ledger  *ledger.Ledger
	Queries store.Querier

	// DB is the same *sql.DB Ledger and Queries wrap, passed because
	// restore.go's confirm route calls internal/backup.Restore, which needs its
	// own write transaction spanning nearly every table (see backup.Restore).
	DB *sql.DB

	// DBFileCheck is /healthz's check that the configured database path still
	// names the file this process opened (see db.FileIdentity). nil skips it.
	DBFileCheck func() error

	Logger *slog.Logger

	// Auth is the bootstrap-account service POST /api/register calls.
	Auth *auth.Auth
	// BaseURL is read once, to derive the session cookie's Secure flag from its
	// scheme (session.go).
	BaseURL string

	// UploadsDir is the local volume receipt photos live on (ADR-011);
	// Config.EnsureUploadsDirWritable proved it before `serve` builds a router.
	UploadsDir string
	BackupDir  string

	// TrustedProxies (Config.TrustedProxies) are the peers whose X-Forwarded-For
	// clientIP believes. nil believes none.
	TrustedProxies []netip.Prefix

	// Demo is the public demo's login (ADR-045), non-nil only under URUNI_DEMO. It
	// is shown on GET /api/session, the two writes that would change it are
	// refused, and every response carries X-Robots-Tag. nil is every other
	// instance, where none of that exists.
	Demo *DemoLogin

	// OffsiteDir is the directory of the off-site backup settings file (ADR-053),
	// offsite.DirFor(URUNI_DB). Empty reads as "no settings could be read".
	OffsiteDir string
	// OffsiteStore builds the S3 client for a set of settings. nil is the real
	// client; tests inject a fake behind the same interface.
	OffsiteStore func(offsite.Config) (offsite.Store, error)
	// OffsiteSave writes the settings file. nil is offsite.SaveSettings; tests
	// inject a failure at a step of the atomic write.
	OffsiteSave func(dir string, s offsite.Settings) error
	// Offsite is the uploader (ADR-053): the status line and /healthz read what it
	// knows, and a press that arms a tick marks itself pending on it. nil is no
	// uploader: the status is blank.
	Offsite OffsiteRunner
	// Backups is how "Cadangkan sekarang" reaches the scheduler's goroutine (ADR-056).
	// nil is no scheduler: the press answers an error.
	Backups BackupPresser

	// MailEnabled is whether this instance relays mail (Config.MailEnabled, off in
	// the demo): GET /api/user tells the signed-in client so, and /api/session
	// never does (ADR-058).
	MailEnabled bool

	// BackupMail answers "Send a backup now" (internal/backupmail). nil is no
	// sender: with mail on, the route answers an error.
	BackupMail BackupMailer

	// SettingsLock is the lock over the settings file, shared with the backup
	// sender so its marks and a passphrase change cannot cross. nil is a private
	// one.
	SettingsLock offsite.SettingsLock

	// Alerts sends the restore alerts (ADR-058 section 3). nil sends none: a test
	// with no mail, and an instance with mail off wired through alerts.New with
	// Enabled false, behave the same.
	Alerts *alerts.Alerter
}

// New builds the router over the embedded SPA assets.
func New(d Deps) http.Handler {
	l, q, sqlDB, logger := d.Ledger, d.Queries, d.DB, d.Logger
	baseURL, backupDir, trustedProxies := d.BaseURL, d.BackupDir, d.TrustedProxies
	now := l.Now

	r := chi.NewRouter()
	// Order matters: requestID first, so everything below logs with the ID;
	// requestLogger next, so the request line still appears when a handler
	// panics; recoverer inside it, so the panic is answered (as a 500) before
	// the request line reads the status.
	r.Use(requestID(logger))
	r.Use(requestLogger(logger))
	r.Use(recoverer(logger))
	if len(trustedProxies) == 0 {
		r.Use(untrustedForwardedFor(logger))
	}
	r.Use(securityHeaders)
	if d.Demo != nil {
		r.Use(noIndex)
	}

	r.Get("/healthz", healthz(d.Build, d.DBFileCheck, pingStore(q), lastDumpIn(backupDir, now), logger,
		offsiteHealth(d.OffsiteDir, backupDir, now, d.Offsite)))

	// The third-party licence notices the binary carries (#521), public like
	// the signed-out footer that links to it. Registered here so the SPA
	// fallback never answers it with the shell.
	r.Get("/third-party-notices", thirdPartyNotices)

	// Every /api route lives under this one mount, so session middleware
	// (LoadAndSave, then sessionRequired for all but the four public routes, see
	// api.go) has one seam to wrap (ADR-021).
	sm := newSessionManager(q, baseURL, logger)

	// The limiters and device-token store read the same injectable clock as the
	// routes (#500), so a test moves every lockout with one fake.
	loginLimiter := newEscalatingRateLimiter(loginRateLimitMaxAttempts, loginRateLimitWindow, loginLockouts, lockoutDecay)
	loginLimiter.now = now
	registerLimiter := newEscalatingRateLimiter(registerRateLimitMaxAttempts, registerRateLimitWindow, loginLockouts, lockoutDecay)
	registerLimiter.now = now
	devices := newDeviceTokens()
	devices.now = now

	a := &api{
		ledger:          l,
		queries:         q,
		sqlDB:           sqlDB,
		logger:          logger,
		auth:            d.Auth,
		sessionManager:  sm,
		loginLimiter:    loginLimiter,
		passwordWaits:   newPasswordWaits(now),
		registerLimiter: registerLimiter,
		devices:         devices,
		trustedProxies:  trustedProxies,
		uploadsDir:      d.UploadsDir,
		backupDir:       backupDir,
		baseURL:         strings.TrimRight(baseURL, "/"),
		demo:            d.Demo,
		now:             now,
		restoreStage:    newRestoreStage(),
		offsiteDir:      d.OffsiteDir,
		offsiteStore:    d.OffsiteStore,
		offsiteSave:     d.OffsiteSave,
		offsiteMu:       d.SettingsLock,
		offsiteRunner:   d.Offsite,
		presses:         d.Backups,
		mailEnabled:     d.MailEnabled,
		backupMail:      d.BackupMail,
		alerts:          d.Alerts,
	}
	if a.offsiteMu == nil {
		a.offsiteMu = offsite.NewSettingsLock()
	}
	if a.offsiteStore == nil {
		a.offsiteStore = newOffsiteClient
	}
	if a.offsiteSave == nil {
		a.offsiteSave = offsite.SaveSettings
	}
	r.Route("/api", a.routes)

	// The public report (ADR-035): outside /api, so no session manager wraps it
	// (no cookie read or set); the slug alone names the fund (ADR-030).
	//
	// Both routes are throttled per client network (#520, report_limit.go), ahead
	// of the slug lookup, so a probe of unknown slugs is counted too.
	reportLimits := newReportLimiter(a, now)
	r.With(reportLimits.middleware("html", reportHTMLLimit, logger)).Get("/report/{slug}", reportHandler(l, q, logger))
	r.With(reportLimits.middleware("pdf", reportPDFLimit, logger)).Get("/report/{slug}/pdf", reportPDFHandler(l, q, logger))

	// The SPA fallback is chi's NotFound handler (ADR-021): registered routes
	// win, so /api and /report still 404 instead of falling through to the shell.
	r.NotFound(spa(d.Assets))

	return r
}

// thirdPartyNotices serves THIRD-PARTY-NOTICES, embedded in the binary, as
// plain text: ~160 kB of licence text that is meant to be read, not rendered.
// It changes only with a release, so a short public cache is safe.
func thirdPartyNotices(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(uruni.ThirdPartyNotices())
}

// health is what /healthz returns. Operator-facing, so English like the CLI
// and logs (ADR-014).
//
// version identifies a tagged deploy; commit identifies an untagged one, where
// version is only `dev`.
type health struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Error   string `json:"error,omitempty"`
	// LastDumpAt is when the newest backup dump in URUNI_BACKUP_DIR was written
	// (#505). Informational: it never changes Status, because the container
	// HEALTHCHECK and Caddy read this route as liveness (ADR-019) and a missed
	// dump is no reason to stop serving. Absent when there is no dump or the
	// directory can't be read.
	LastDumpAt *string `json:"last_dump_at,omitempty"` // wireTime (ADR-057), like every time below
	// LastOffsiteAt and LastDailyDumpAt are the two off-site fields (ADR-053,
	// "Status is a line and two /healthz fields"), present only when off-site
	// backups are set up and never touching Status, like LastDumpAt. The first is
	// the instant of the newest daily dump the bucket is known to hold under the
	// current key generation; the second the newest local daily dump. When they are
	// equal the newest daily dump is off-site, and that is all it proves.
	LastOffsiteAt   *string `json:"last_offsite_at,omitempty"`
	LastDailyDumpAt *string `json:"last_daily_dump_at,omitempty"`
	// Offsite is "needs_attention" when the off-site settings file is there and
	// cannot be read or used, and absent otherwise. Without it a broken file looks
	// exactly like off-site never set up (both fields above vanish), so a monitor
	// alerting on a stale last_offsite_at goes quiet instead of firing. It never
	// touches Status either, and names nothing about the destination.
	Offsite string `json:"offsite,omitempty"`
}

// healthzPingTimeout bounds /healthz's database query (#505). It is under the
// Dockerfile HEALTHCHECK's 3s timeout, so a slow store answers 503 with a
// body rather than timing out with none, and long enough that the single
// shared connection (ADR-004) held by a normal write or a backup read
// (milliseconds here) does not read as down. One slow probe is not a restart:
// the HEALTHCHECK needs three failures in a row.
const healthzPingTimeout = 2 * time.Second

// pingStore is /healthz's database probe: the generated Ping query
// (SELECT 1) through the handlers' store, proving the connection can answer,
// not only that the file exists.
func pingStore(q store.Querier) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := q.Ping(ctx)
		return err
	}
}

// lastDumpIn reads the newest dump's time from backupDir's file names: a
// directory listing, no file opened. A dump dated later than now is not it (ADR-062).
func lastDumpIn(backupDir string, now func() time.Time) func() (time.Time, bool) {
	return func() (time.Time, bool) {
		dumps, err := backup.ListDumps(backupDir)
		if dumps = backup.DatedBy(dumps, now()); err != nil || len(dumps) == 0 {
			return time.Time{}, false
		}
		return dumps[0].When, true
	}
}

// offsiteHealth fills the two off-site fields when off-site backups are set up:
// the settings file is read on each probe (a small file, and the answer must follow
// a save or a removal at once) and an absent, unusable or switched-off one leaves
// both out; an unusable one sets offsite to needs_attention instead. last_daily_dump_at is a directory listing, no file opened, and since ADR-056 it counts manual dumps too (daily and manual are what uploads, so equality with last_offsite_at still means the newest dump is off-site);
// last_offsite_at is what the uploader last learned from the bucket, absent until
// its first run has listed it.
func offsiteHealth(settingsDir, backupDir string, now func() time.Time, runner OffsiteRunner) func(*health) {
	return func(h *health) {
		if settingsDir == "" {
			return
		}
		s, err := offsite.LoadSettings(settingsDir)
		if err != nil {
			h.Offsite = offsiteNeedsAttention
			return
		}
		if !s.HasDestination() {
			return
		}
		if when, ok := backup.NewestUploadableDump(backupDir, now()); ok {
			at := wireTime(when)
			h.LastDailyDumpAt = &at
		}
		if runner == nil {
			return
		}
		if when := runner.Status().LastOffsiteAt; !when.IsZero() {
			at := wireTime(when)
			h.LastOffsiteAt = &at
		}
	}
}

// healthz is unauthenticated by design: the dev-server readiness poll and the
// container HEALTHCHECK call it before any session exists (ADR-019).
//
// It is a liveness check: "is this process serving?". A check that probed the
// store would misfire more often under load on the single shared connection
// (ADR-004), and a 503 turns a busy file into a restart loop. A dependency
// worth reporting belongs here as a non-ok status, not a second endpoint.
//
// Two exceptions. (#278): the database path no longer naming the file this
// process opened. That is a stat of a path, which cannot queue behind a
// write, and the process is serving data that vanishes at its next restart,
// so it answers 503 and logs at error level. The red HEALTHCHECK is the
// alarm; nothing refuses writes, since the fix is a restart onto the right
// file.
//
// (#505): a store that cannot answer SELECT 1 within healthzPingTimeout.
// The timeout answers the busy-store worry above, and a database that can't
// answer a trivial query is not serving the treasurer either.
//
// Either way the body says only "database unavailable"; the detail, which
// can carry the database path, goes to the log, never to an unauthenticated
// caller (#505).
//
// extras are further informational fields (offsiteHealth); like lastDump they
// never change the status.
func healthz(build Build, dbFileCheck func() error, ping func(context.Context) error, lastDump func() (time.Time, bool), logger *slog.Logger, extras ...func(*health)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := health{Status: "ok", Version: build.Version, Commit: build.Commit}
		code := http.StatusOK
		fail := func(msg string, err error) {
			loggerFrom(r.Context(), logger).Error(msg, "error", err)
			body.Status = "error"
			body.Error = "database unavailable"
			code = http.StatusServiceUnavailable
		}
		if dbFileCheck != nil {
			if err := dbFileCheck(); err != nil {
				fail("database file check failed", err)
			}
		}
		if code == http.StatusOK && ping != nil {
			ctx, cancel := context.WithTimeout(r.Context(), healthzPingTimeout)
			err := ping(ctx)
			cancel()
			if err != nil {
				fail("database ping failed", err)
			}
		}
		if lastDump != nil {
			if when, ok := lastDump(); ok {
				at := wireTime(when)
				body.LastDumpAt = &at
			}
		}
		for _, extra := range extras {
			extra(&body)
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
}

// spa serves the built bundle, falling back to index.html so client-side
// routes survive a reload. It is chi's NotFound handler, so /api and /report
// never reach it: a registered route always wins, which keeps those
// namespaces 404-ing instead of returning the SPA shell.
func spa(assets fs.FS) http.HandlerFunc {
	files := http.FileServerFS(assets)

	return func(w http.ResponseWriter, r *http.Request) {
		if isServerRoute(r.URL.Path) {
			http.NotFound(w, r)
			return
		}

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")

		servesShell := name == "" || name == "index.html"
		hashed := strings.HasPrefix(name, "assets/")
		if name != "" {
			// A directory is never listed (#506); it reads as a client-side route.
			if info, err := fs.Stat(assets, name); err != nil || info.IsDir() {
				// A missing file under assets/ is a chunk an older shell still names after a
				// deploy. The shell would arrive as JavaScript and fail confusingly; a 404 is
				// what the browser can report.
				if hashed && err != nil {
					http.NotFound(w, r)
					return
				}
				// Not a real asset: a client-side route. Serve the shell.
				r = r.Clone(r.Context())
				r.URL.Path = "/"
				servesShell = true
				hashed = false
			}
		}

		// The two responses that must never come from a stale browser cache
		// (ADR-008). Every other asset is content-hashed. These keep their names
		// across deploys, so a cached copy is how "I updated the server but my phone
		// shows the old app" happens: index.html names the current hashed assets, and
		// sw.js is what notices a new build.
		if servesShell || name == "sw.js" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		// Everything under assets/ is Vite's content-hashed output, so a cached copy
		// is never stale (#506). Embedded files carry no modification time, so
		// without this there is no Last-Modified or ETag and every load re-downloaded
		// the bundle over mobile data.
		if hashed {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}

		files.ServeHTTP(w, r)
	}
}

func isServerRoute(p string) bool {
	for _, prefix := range []string{"/api", "/report"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}
