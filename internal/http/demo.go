package http

import "net/http"

// DemoLogin is the public demo's shared treasurer login (ADR-045). A non-nil
// Deps.Demo is the whole of "demo mode" in this package: with it nil none of
// what follows exists.
//
// It is the credentials of a fund that is public by design, every character of
// which is in the repository, and so the one place a password is put on the wire
// to an unauthenticated caller.
type DemoLogin struct {
	Email    string
	Password string
}

// noIndex marks every response, the SPA shell, the API and the public report
// alike, as not for a search engine: a demo found through a search is the
// failure ADR-045 decision 6 exists to prevent. A header here, not a fly.toml
// rule, because this is tested and Fly's header rewriting is not. It only sets
// the header; a route that sets its own (the report) overwrites it with the same
// value.
func noIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		next.ServeHTTP(w, r)
	})
}

// refuseInDemo refuses the two writes that would change the shared login
// (ADR-045 decision 2): either one locks every later visitor out of the
// pre-filled credentials until the next reset. Outside the demo it is a
// pass-through. It sits behind the session gate, so a signed-out caller still
// gets the 401 and learns nothing about the mode. 403, like
// wrong_current_password: she is signed in, only not allowed this. Its own code,
// so the SPA words it.
func (a *api) refuseInDemo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.demo == nil {
			next.ServeHTTP(w, r)
			return
		}
		writeAPIError(w, http.StatusForbidden, "demo_login_locked", "The demo login cannot be changed.")
	})
}

// refuseOffsiteInDemo refuses the off-site backup settings' three writes in the
// demo (ADR-053). "Cadangkan sekarang" is not among them since ADR-056: with no
// off-site storage possible, a press only ever writes a local manual dump, bounded
// by its three slots. The demo's
// login is published, so any visitor could otherwise make the server send
// requests to an address of their choosing, and the test's two encryptions would
// run scrypt at 128 MiB on a small machine. A sibling of
// refuseInDemo rather than a parameter of it, because error_codes_test reads each
// code from a string literal at the writeAPIError call. Outside the demo it is a
// pass-through; behind the session gate, like refuseInDemo, so a signed-out caller
// learns nothing about the mode. 403 for the same reason. The `.age` upload the
// restore route accepts is refused by the same code, where it lands
// (refuseAgeUploadInDemo).
func (a *api) refuseOffsiteInDemo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.demo == nil {
			next.ServeHTTP(w, r)
			return
		}
		writeAPIError(w, http.StatusForbidden, "demo_offsite_locked", "Off-site backups cannot be set up in the demo.")
	})
}

// refuseAgeUploadInDemo is refuseOffsiteInDemo for the one place it cannot sit in
// front of the route: an encrypted file is only known for one when the upload's
// first bytes have been read. Opening it runs scrypt at 128 MiB for anyone who can
// reach the published login, so the demo refuses before it does. It answers and
// reports true in the demo, and does nothing outside it.
func (a *api) refuseAgeUploadInDemo(w http.ResponseWriter) bool {
	if a.demo == nil {
		return false
	}
	writeAPIError(w, http.StatusForbidden, "demo_offsite_locked", "Off-site backups cannot be set up in the demo.")
	return true
}
