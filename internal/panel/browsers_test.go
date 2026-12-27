package panel

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func aBrowser(t *testing.T, host string) alert.Browser {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	b, err := alert.ParseBrowser(fmt.Sprintf(`{"endpoint":"https://%s/s3cret","keys":{"p256dh":%q,"auth":%q}}`,
		host, b64(key.PublicKey().Bytes()), b64(make([]byte, 16))))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// hosts is where alerts have come since the last take.
func (in *inbox) hosts() string {
	var hosts []string
	for _, got := range in.take() {
		host, _, _ := strings.Cut(got, ":")
		hosts = append(hosts, host)
	}
	return strings.Join(hosts, " ")
}

func TestAlertBrowsers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedAccess, `UPDATE users SET is_admin = 1 WHERE id IN (2, 3)`)
		in := withInbox(t, f, "ntfy.example")
		for id, host := range []string{1: "a.example", 2: "b.example", 3: "c.example"} {
			if id == 0 {
				continue
			}
			if err := f.svc.AddAlertBrowser(t.Context(), Actor{UserID: int64(id), Admin: true}, "on "+host, aBrowser(t, host)); err != nil {
				t.Fatal(err)
			}
		}
		crashes := 0
		crash := func() string {
			f.node.emit(event(1, nodeapi.StateRunning, nodeapi.StateCrashed, crashes))
			got := in.hosts()
			f.node.emit(event(1, nodeapi.StateStarting, nodeapi.StateRunning, crashes+1))
			in.take()
			crashes += 2
			return got
		}
		if got := crash(); got != "a.example b.example c.example ntfy.example" {
			t.Errorf("a crash was told to %q, want everyone", got)
		}
		for _, change := range []string{`UPDATE users SET disabled = 1 WHERE id = 2`, `UPDATE users SET is_admin = 0 WHERE id = 3`} {
			if _, err := f.db.ExecContext(t.Context(), change); err != nil {
				t.Fatal(err)
			}
		}
		if got := crash(); got != "a.example ntfy.example" {
			t.Errorf("a crash was told to %q, want no disabled user's or former admin's browser", got)
		}
		for _, id := range []int64{2, 3} {
			if err := f.svc.TestAlertBrowser(t.Context(), CLI, id); !errors.Is(err, ErrNoAlertTarget) || in.hosts() != "" {
				t.Errorf("a test to browser %d: %v, want ErrNoAlertTarget", id, err)
			}
		}
		if err := f.svc.TestAlertBrowser(t.Context(), CLI, 1); err != nil || in.hosts() != "a.example" {
			t.Errorf("a test: %v", err)
		}
		list, err := f.svc.AlertBrowsers(t.Context(), CLI)
		for i := range list {
			if list[i].Last.At.IsZero() {
				t.Errorf("nothing about the last alert to %s", list[i].Name)
			}
			list[i].Last = Delivery{}
		}
		want := []AlertBrowser{
			{ID: 1, Name: "on a.example", Place: "a.example", User: "root"},
			{ID: 2, Name: "on b.example", Place: "b.example", User: "owner", Paused: true},
			{ID: 3, Name: "on c.example", Place: "c.example", User: "operator", Paused: true},
		}
		if err != nil || !slices.Equal(list, want) {
			t.Errorf("AlertBrowsers = %+v, %v; want %+v", list, err, want)
		}
		if f.logs.Len() != 0 {
			t.Errorf("logs: %s", f.logs)
		}
	})
}

// A browser that takes no more notifications is forgotten, after one try.
func TestAlertBrowserIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedAccess)
		in := withInbox(t, f)
		in.answer["a.example"] = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGone) }
		add := func() {
			if err := f.svc.AddAlertBrowser(t.Context(), Actor{UserID: 1, Admin: true}, "phone", aBrowser(t, "a.example")); err != nil {
				t.Fatal(err)
			}
		}
		add()
		f.node.emit(event(1, nodeapi.StateRunning, nodeapi.StateCrashed, 0))
		if got := in.hosts(); got != "a.example" {
			t.Errorf("sent to %q, want one try", got)
		}
		if list, err := f.svc.AlertBrowsers(t.Context(), CLI); err != nil || len(list) != 0 {
			t.Errorf("AlertBrowsers = %v, %v; want none", list, err)
		}
		if logs := f.logs.String(); !strings.Contains(logs, "phone") || strings.Contains(logs, "s3cret") {
			t.Errorf("logs = %s, want the browser's name and no secret", logs)
		}
		add()
		err := f.svc.TestAlertBrowser(t.Context(), CLI, 2)
		if message, _ := Refusal(err); message != "the alert did not arrive: the browser takes no more notifications" {
			t.Errorf("a test says %q", message)
		}
		if got := scalar(t, f.db, `SELECT count(*) FROM push_browsers`); got != "0" {
			t.Errorf("%s browsers are left", got)
		}
	})
}

func TestChangeAlertBrowsers(t *testing.T) {
	f := newFixture(t, seedDemo, seedAccess, `UPDATE users SET is_admin = 1 WHERE id = 2`)
	root, other := Actor{UserID: 1, Admin: true}, Actor{UserID: 2, Admin: true}
	browser := aBrowser(t, "a.example")
	key, err := f.svc.PushKey(t.Context(), root)
	if again, errAgain := f.svc.PushKey(t.Context(), other); err != nil || errAgain != nil || key == "" || again != key {
		t.Errorf("PushKey = %q, %v, then %q, %v; want the same", key, err, again, errAgain)
	}
	if err := f.svc.AddAlertBrowser(t.Context(), root, " phone ", browser); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddAlertBrowser(t.Context(), other, "tablet", browser); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.db, `SELECT group_concat(concat_ws('|', id, user_id, name, endpoint)) FROM push_browsers`); got != "1|2|tablet|https://a.example/s3cret" {
		t.Errorf("stored %q, want it once, of who added it last", got)
	}
	if err := f.svc.AddAlertBrowser(t.Context(), root, " ", browser); !errors.Is(err, ErrAlertName) {
		t.Errorf("no name: %v, want ErrAlertName", err)
	}
	if err := f.svc.RemoveAlertBrowser(t.Context(), root, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveAlertBrowser(t.Context(), root, 1); !errors.Is(err, ErrNoAlertTarget) {
		t.Errorf("removing it again: %v, want ErrNoAlertTarget", err)
	}
	log := scalar(t, f.db, `SELECT group_concat(user_id || '|' || action || '|' || detail, ', ' ORDER BY id) FROM audit_log`)
	if want := "1|alert_browser_add|phone, a.example, 2|alert_browser_add|tablet, a.example, 1|alert_browser_remove|tablet"; log != want {
		t.Errorf("audit rows = %q, want %q", log, want)
	}
}

func TestAlertBrowsersAreForAdmins(t *testing.T) {
	f := newAccessFixture(t)
	browser := aBrowser(t, "a.example")
	for _, name := range []string{"viewer", "operator", "owner"} {
		by := accessActors[name]
		_, listErr := f.svc.AlertBrowsers(t.Context(), by)
		key, keyErr := f.svc.PushKey(t.Context(), by)
		for what, err := range map[string]error{
			"list": listErr, "key": keyErr,
			"add":    f.svc.AddAlertBrowser(t.Context(), by, "x", browser),
			"remove": f.svc.RemoveAlertBrowser(t.Context(), by, 1),
			"test":   f.svc.TestAlertBrowser(t.Context(), by, 1),
		} {
			if !errors.Is(err, ErrForbidden) || key != "" {
				t.Errorf("%s: %s = %v, want ErrForbidden", name, what, err)
			}
		}
	}
	if err := f.svc.AddAlertBrowser(t.Context(), CLI, "x", browser); !errors.Is(err, ErrForbidden) {
		t.Errorf("the CLI adds one: %v, want ErrForbidden", err)
	}
	if got := scalar(t, f.db, `SELECT count(*) FROM push_browsers`); got != "0" {
		t.Errorf("%s browsers were added", got)
	}
}

// What is wrong with browsers keeps no alert from the other places.
func TestAlertWithoutBrowsers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedAccess, `UPDATE settings SET push_key = zeroblob(32)`)
		in := withInbox(t, f, "ntfy.example")
		if err := f.svc.AddAlertBrowser(t.Context(), Actor{UserID: 1, Admin: true}, "phone", aBrowser(t, "a.example")); err != nil {
			t.Fatal(err)
		}
		f.node.emit(event(1, nodeapi.StateRunning, nodeapi.StateCrashed, 0))
		if got := in.hosts(); got != "ntfy.example" || !strings.Contains(f.logs.String(), "read the push key") {
			t.Errorf("sent to %q, logged %s", got, f.logs)
		}
	})
}

// A new password for an account that someone else may have been in also ends
// what that person set up to be told.
func TestResetPassword_ForgetsBrowsers(t *testing.T) {
	f := newFixture(t, seedDemo, seedAccess)
	for id, host := range map[int64]string{1: "a.example", 2: "b.example"} {
		if err := f.svc.AddAlertBrowser(t.Context(), Actor{UserID: id, Admin: true}, "phone", aBrowser(t, host)); err != nil {
			t.Fatal(err)
		}
	}
	a, err := NewAccounts(t.Context(), f.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResetPassword(t.Context(), CLI, 1); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.db, `SELECT group_concat(user_id) FROM push_browsers`); got != "2" {
		t.Errorf("browsers of users %q are left, want only the other user's", got)
	}
}
