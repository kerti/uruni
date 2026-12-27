package http

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// ADR-063: a restore or an undo whose session another device ends while it waits is
// refused as signed out, and what the other device did stands.
func TestARestoreIsRefusedWhenItsSessionEndedWhileItWaited(t *testing.T) {
	t.Parallel()
	const restored, renamed = "Test Fund", "Renamed after the backup"
	confirm := func(w *leavingWorld, zip []byte) (string, any) {
		upload := decodeInspectToken(w.t, postRestoreInspect(w.t, w.as(w.mine), zip))
		return "/api/restore/confirm", restoreConfirmRequest{Token: upload, CurrentPassword: fixturePassword}
	}
	undo := func(w *leavingWorld, _ []byte) (string, any) {
		return "/api/restore/undo", undoRestoreRequest{Name: currentOffer(w.t, w.as(w.mine)), CurrentPassword: fixturePassword}
	}
	otherRestores := func(w *leavingWorld) string {
		rec := postUndo(w.t, w.as(w.other), currentOffer(w.t, w.as(w.other)), fixturePassword)
		if rec.Code != http.StatusOK {
			w.t.Fatalf("the other device's undo = %d %s", rec.Code, rec.Body.String())
		}
		return sessionCookie(rec)
	}
	otherChangesPassword := func(w *leavingWorld) string {
		rec := postRaw(w.as(w.other), "/api/user/password", `{"new_password":"another-long-password-1","current_password":"`+fixturePassword+`"}`)
		if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
			w.t.Fatalf("the other device's password change = %d %s", rec.Code, rec.Body.String())
		}
		return sessionCookie(rec)
	}

	for _, tc := range []struct {
		name  string
		ask   func(*leavingWorld, []byte) (string, any)
		other func(*leavingWorld) string
		want  string // the fund's name afterwards: the other device's doing, not the refused restore's
	}{
		{"a restore, after another restore", confirm, otherRestores, renamed},
		{"a restore, after a password change", confirm, otherChangesPassword, "Renamed again"},
		{"an undo, after another undo", undo, otherRestores, renamed},
		{"an undo, after a password change", undo, otherChangesPassword, restored},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newLeavingWorld(t)
			w.rename(restored)
			zip := downloadRealBackupZip(t, w.as(w.mine))
			w.rename(renamed)
			// A first restore, so that there is an offer to undo.
			first := postRestoreConfirm(t, w.as(w.mine), decodeInspectToken(t, postRestoreInspect(t, w.as(w.mine), zip)), fixturePassword)
			if first.Code != http.StatusOK {
				t.Fatalf("the first restore = %d %s", first.Code, first.Body.String())
			}
			w.mine = sessionCookie(first)
			w.signInOther()
			if tc.want == "Renamed again" {
				w.rename(tc.want)
			}

			path, body := tc.ask(w, zip)
			rec := w.post(context.Background(), path, body, func() {
				w.accepted = nil // the other device's own password check
				w.other = tc.other(w)
			})
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"unauthenticated"`) {
				t.Errorf("POST %s = %d %s, want 401 unauthenticated", path, rec.Code, rec.Body.String())
			}
			if code := getPath(w.as(w.mine), "/api/fund").Code; code != http.StatusUnauthorized {
				t.Errorf("the refused device = %d, want 401", code)
			}
			fund := getPath(w.as(w.other), "/api/fund")
			if fund.Code != http.StatusOK {
				t.Fatalf("the other device = %d, want still signed in", fund.Code)
			}
			if got := decodeInto[fundResponse](t, fund).Name; got != tc.want {
				t.Errorf("fund = %q, want %q", got, tc.want)
			}
		})
	}
}
