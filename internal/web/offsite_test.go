package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) Offsite(_ context.Context, by panel.Actor) (panel.OffsiteTarget, error) {
	switch {
	case !by.Admin:
		return panel.OffsiteTarget{}, panel.ErrForbidden
	case f.offsite == nil:
		return panel.OffsiteTarget{}, fmt.Errorf("off-site backups: %w", panel.ErrNoOffsite)
	}
	return *f.offsite, nil
}

// storage records a change to off-site backups, by an admin.
func (f *fakePanel) storage(by panel.Actor, format string, args ...any) error {
	if !by.Admin {
		return panel.ErrForbidden
	}
	f.tasks = append(f.tasks, fmt.Sprintf(format, args...))
	return f.offsiteErr
}

func (f *fakePanel) SetOffsite(_ context.Context, by panel.Actor, t offsite.Target, passphrase string, keep int) error {
	return f.storage(by, "set %s|%s|%s|%s|%s|%s|%d", t.Address, t.Region, t.Folder, t.Username, t.Secret, passphrase, keep)
}

func (f *fakePanel) ChangeOffsite(_ context.Context, by panel.Actor, passphrase string, keep int) error {
	return f.storage(by, "change %s|%d", passphrase, keep)
}

func (f *fakePanel) RemoveOffsite(_ context.Context, by panel.Actor) error {
	return f.storage(by, "remove")
}

func (f *fakePanel) OlderCopies(_ context.Context, by panel.Actor) ([]panel.Copy, error) {
	if !by.Admin {
		return nil, panel.ErrForbidden
	}
	return f.older, f.olderErr
}

func (f *fakePanel) RestoreOlder(_ context.Context, by panel.Actor, id int64, file panel.CopyFile, passphrase string) error {
	return f.storage(by, "restore %d %s|%s", id, file, passphrase)
}

func (f *fakePanel) DeleteOlder(_ context.Context, by panel.Actor, file panel.CopyFile) error {
	return f.storage(by, "delete %s", file)
}

const (
	olderName = "cblstk-abcdefghijklmnopqrst/3/20261214T030000Z-auto.old-smp.tar.gz.age"
	s3cret    = "s3cret-s3cret"
)

func mustCopy(name string, size int64) panel.Copy {
	f, err := panel.ParseCopyFile(name)
	if err != nil {
		panic(err)
	}
	return panel.Copy{CopyFile: f, Size: size}
}

// offsitePanel has a storage, an older copy, and servers of which only the
// second can have its world replaced.
func offsitePanel() *fakePanel {
	p := demoPanel()
	p.offsite = &panel.OffsiteTarget{
		Kind: offsite.S3, Address: "https://s3.example", Region: "garage", Folder: "my-bucket", Username: "GK1", Keep: 9,
		Last: panel.Delivery{At: time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC)},
	}
	p.older = []panel.Copy{mustCopy(olderName, 5<<20)}
	return p
}

func TestOffsitePage(t *testing.T) {
	rec, _ := serve(offsitePanel(), "GET", "/admin/offsite", false)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	wantBody(t, body,
		"<title>Off-site backups - Cobblestack</title>", "S3, my-bucket at s3.example",
		"The last copy was made on 2026-12-28 10:30 UTC.",
		`href="/admin/offsite/older"`, `action="/admin/offsite/change"`, `action="/admin/offsite/remove"`, `action="/admin/offsite"`,
		`name="address" value="https://s3.example"`, `name="region" value="garage"`, `name="bucket" value="my-bucket"`, `name="key" value="GK1"`,
		`name="keep" min="1" max="1000" value="9"`,
	)
	for _, not := range []string{"admin-notice", "admin-error", "no-offsite"} {
		if strings.Contains(body, not) {
			t.Errorf("the plain page has %q", not)
		}
	}

	rec, _ = serve(demoPanel(), "GET", "/admin/offsite", false)
	body = rec.Body.String()
	wantBody(t, body, `data-testid="no-offsite"`, `action="/admin/offsite"`, `name="region" value="auto"`, `name="keep" min="1" max="1000" value="7"`,
		"(you make it up: at least 12 characters)")
	if rec.Code != http.StatusOK || strings.Contains(body, "/admin/offsite/") {
		t.Errorf("without a storage: %d, and the page offers to change it", rec.Code)
	}
	users, _ := request(handlerWith(&fakeAccounts{}), "GET", "/admin/users", goodToken, nil, nil)
	wantBody(t, users.Body.String(), `<a href="/admin/offsite">`)
}

func TestLastCopy(t *testing.T) {
	at := time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC)
	for want, last := range map[string]panel.Delivery{
		"Nothing was copied since cblstk started or the storage was set up.":     {},
		"The last copy was made on 2026-12-28 10:30 UTC.":                        {At: at},
		"The last copy, on 2026-12-28 10:30 UTC, failed: 403 &lt;Forbidden&gt;.": {At: at, Problem: "403 <Forbidden>"},
	} {
		p := offsitePanel()
		p.offsite.Last = last
		rec, _ := serve(p, "GET", "/admin/offsite", false)
		wantBody(t, rec.Body.String(), want)
	}
}

func storageForm(change ...string) url.Values {
	form := url.Values{
		"address": {"https://s3.example"}, "region": {"garage"}, "bucket": {"my-bucket"}, "key": {"GK1"}, "secret": {s3cret},
		"passphrase": {s3cret + "!"}, "again": {s3cret + "!"}, "keep": {"5"},
	}
	for i := 0; i < len(change); i += 2 {
		form.Set(change[i], change[i+1])
	}
	return form
}

func TestOffsiteChanges(t *testing.T) {
	const asked = "set https://s3.example|garage|my-bucket|GK1|s3cret-s3cret|s3cret-s3cret!|5"
	tests := []struct {
		name     string
		path     string
		form     url.Values
		err      error
		none     bool // no storage is set up
		wantCode int
		wantTask string
		want     []string
	}{
		{name: "set up", form: storageForm(), none: true, wantCode: 200, wantTask: asked, want: []string{"Backups are copied to my-bucket at s3.example now."}},
		{name: "with the passphrase as it is", form: storageForm("passphrase", "", "again", ""), wantCode: 200, wantTask: "set https://s3.example|garage|my-bucket|GK1|s3cret-s3cret||5"},
		{
			name: "a bad address", form: storageForm("address", "http://s3.example", "region", "<here>"), wantCode: 400,
			want: []string{"Invalid address: use https://", `value="http://s3.example"`, `value="&lt;here&gt;"`, `value="my-bucket"`, `value="GK1"`, `max="1000" value="5"`},
		},
		{name: "no region", form: storageForm("region", ""), none: true, wantCode: 400, want: []string{"Invalid region.", `name="region" value=""`}},
		{name: "a bad bucket", form: storageForm("bucket", "a/b"), wantCode: 400, want: []string{"Invalid bucket: only its name.", `value="a/b"`}},
		{name: "two passphrases", form: storageForm("again", "other"), wantCode: 400, want: []string{"The two passphrases are not the same."}},
		{name: "a short passphrase", form: storageForm(), err: fmt.Errorf("set up: %w", panel.ErrPassphraseRules), wantCode: 400, wantTask: asked, want: []string{"The passphrase must have 12 to"}},
		{name: "no number", form: storageForm("keep", "many"), wantCode: 400, want: []string{"The number of copies to keep must be from 1 to 1000.", `max="1000" value="many"`}},
		{name: "the storage refuses", form: storageForm(), err: fmt.Errorf("set up: %w: 403 Forbidden", panel.ErrStorage), wantCode: 502, wantTask: asked, want: []string{"The off-site storage can&#39;t be used", `value="my-bucket"`}},
		{name: "broken", form: storageForm(), err: errors.New("10.0.0.9 on fire"), wantCode: 500, wantTask: asked},
		{name: "change", path: "/change", form: storageForm(), wantCode: 200, wantTask: "change s3cret-s3cret!|5", want: []string{"Saved."}},
		{name: "change the number only", path: "/change", form: url.Values{"keep": {"3"}}, wantCode: 200, wantTask: "change |3", want: []string{"Saved."}},
		{name: "change to two passphrases", path: "/change", form: storageForm("again", ""), wantCode: 400, want: []string{"The two passphrases are not the same."}},
		{name: "change what isn't there", path: "/change", form: storageForm(), err: panel.ErrNoOffsite, none: true, wantCode: 404, wantTask: "change s3cret-s3cret!|5", want: []string{"No storage is set up for off-site backups."}},
		{name: "remove", path: "/remove", wantCode: 200, wantTask: "remove", want: []string{"The copies stay where they are."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := offsitePanel()
			p.offsiteErr = tt.err
			if tt.none {
				p.offsite = nil
			}
			rec, logs := request(panelHandler(p), "POST", "/admin/offsite"+tt.path, goodToken, orEmpty(tt.form), nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode || strings.Join(p.tasks, ",") != tt.wantTask {
				t.Errorf("status %d, asked for %q; want %d and %q", rec.Code, p.tasks, tt.wantCode, tt.wantTask)
			}
			wantBody(t, body, tt.want...)
			if strings.Contains(body+logs, s3cret) || strings.Contains(body, "10.0.0.9") {
				t.Errorf("the page or the log shows a secret or a cause: %s\n%s", body, logs)
			}
			if tt.wantCode != 500 && (tt.wantCode == 200) == strings.Contains(body, "admin-error") {
				t.Errorf("status %d, but the page says otherwise", tt.wantCode)
			}
		})
	}
}

func TestOlderCopies(t *testing.T) {
	rec, _ := serve(offsitePanel(), "GET", "/admin/offsite/older", false)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	wantBody(t, rec.Body.String(), "old-smp", "cblstk-abcdefghijklmnopqrst/3", "2026-12-14 03:00:00 UTC", "scheduled", "5.0 MiB",
		`name="copy" value="`+olderName+`"`, `action="/admin/offsite/older/restore"`, `action="/admin/offsite/older/delete"`)

	p := offsitePanel()
	p.older = nil
	rec, _ = serve(p, "GET", "/admin/offsite/older", false)
	wantBody(t, rec.Body.String(), `data-testid="no-older"`)

	for err, want := range map[error]int{panel.ErrNoOffsite: 404, fmt.Errorf("%w: no answer in a minute", panel.ErrStorage): 502, errors.New("on fire"): 500} {
		p.olderErr = err
		rec, logs := serve(p, "GET", "/admin/offsite/older", false)
		body := rec.Body.String()
		if rec.Code != want || strings.Contains(body, "fire") || strings.Contains(body, "no-older") || (want == 500) != strings.Contains(logs, "fire") {
			t.Errorf("%v: %d, body %s, log %q; want %d", err, rec.Code, body, logs, want)
		}
	}
}

func TestOlderCopyActions(t *testing.T) {
	restore := func(more ...string) url.Values {
		form := url.Values{"copy": {olderName}}
		for i := 0; i < len(more); i += 2 {
			form.Set(more[i], more[i+1])
		}
		return form
	}
	const ask = `data-testid="older-restore"`
	tests := []struct {
		name     string
		path     string
		form     url.Values
		err      error
		wantCode int
		wantTask string
		want     []string
		not      []string
	}{
		{
			name: "restore asks into which server", path: "/restore", form: restore(), wantCode: 200,
			want: []string{ask, "old-smp of 2026-12-14 03:00:00 UTC", `<option value="2">smp</option>`}, not: []string{`<option value="1">`, `name="passphrase"`, "older-list"},
		},
		{name: "restore into no server", path: "/restore", form: restore("server", "x"), wantCode: 200, want: []string{ask}},
		{name: "restore", path: "/restore", form: restore("server", "2"), wantCode: 303, wantTask: "restore 2 " + olderName + "|"},
		{name: "restore with a passphrase", path: "/restore", form: restore("server", "2", "passphrase", s3cret), wantCode: 303, wantTask: "restore 2 " + olderName + "|" + s3cret},
		{
			name: "another passphrase", path: "/restore", form: restore("server", "2", "passphrase", s3cret), err: fmt.Errorf("restore: %w", offsite.ErrPassphrase),
			wantCode: 400, wantTask: "restore 2 " + olderName + "|" + s3cret, want: []string{ask, "The copy was made with another passphrase.", `name="passphrase"`, `<option value="2" selected>smp</option>`},
		},
		{name: "a server that started", path: "/restore", form: restore("server", "2"), err: nodeapi.ErrRunning, wantCode: 409, wantTask: "restore 2 " + olderName + "|", want: []string{ask, "admin-error"}},
		{name: "a server that is gone", path: "/restore", form: restore("server", "7"), err: panel.ErrNotFound, wantCode: 404, wantTask: "restore 7 " + olderName + "|"},
		{name: "not a copy", path: "/restore", form: url.Values{"copy": {"../x"}}, wantCode: 404, want: []string{"There is no such copy.", "older-list"}},
		{name: "delete", path: "/delete", form: restore(), wantCode: 200, wantTask: "delete " + olderName, want: []string{"Deleted the copy of old-smp of 2026-12-14 03:00:00 UTC."}},
		{name: "delete at a storage that is down", path: "/delete", form: restore(), err: fmt.Errorf("%w: 503", panel.ErrStorage), wantCode: 502, wantTask: "delete " + olderName, want: []string{"The off-site storage can&#39;t be used"}, not: []string{"Deleted"}},
		{name: "delete what is no copy", path: "/delete", form: url.Values{}, wantCode: 404, want: []string{"There is no such copy."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := offsitePanel()
			p.offsiteErr = tt.err
			rec, logs := request(panelHandler(p), "POST", "/admin/offsite/older"+tt.path, goodToken, tt.form, nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode || strings.Join(p.tasks, ",") != tt.wantTask {
				t.Errorf("status %d, asked for %q; want %d and %q", rec.Code, p.tasks, tt.wantCode, tt.wantTask)
			}
			if tt.wantCode == http.StatusSeeOther && rec.Header().Get("Location") != "/servers/2" {
				t.Errorf("sent to %q, want the server's page", rec.Header().Get("Location"))
			}
			wantBody(t, body, tt.want...)
			for _, not := range tt.not {
				if strings.Contains(body, not) {
					t.Errorf("body contains %q", not)
				}
			}
			if strings.Contains(body+logs, s3cret) {
				t.Errorf("the page or the log shows the passphrase: %s\n%s", body, logs)
			}
		})
	}

	p := offsitePanel()
	p.servers = p.servers[:1]
	rec, _ := request(panelHandler(p), "POST", "/admin/offsite/older/restore", goodToken, restore(), nil)
	if body := rec.Body.String(); !strings.Contains(body, `data-testid="no-target"`) || strings.Contains(body, "<select") {
		t.Errorf("with no server that is stopped: %s", body)
	}
}

func TestOffsitePages_Refused(t *testing.T) {
	good := storageForm("copy", olderName, "server", "2")
	ask := url.Values{"copy": {olderName}}
	for _, tt := range []struct {
		method, path string
		form         url.Values
	}{
		{"GET", "", nil}, {"POST", "", good}, {"POST", "", url.Values{}}, {"POST", "/change", good}, {"POST", "/change", url.Values{}}, {"POST", "/remove", good},
		{"GET", "/older", nil}, {"POST", "/older/restore", good}, {"POST", "/older/restore", ask}, {"POST", "/older/restore", url.Values{}},
		{"POST", "/older/delete", good}, {"POST", "/older/delete", url.Values{}},
	} {
		for token, want := range map[string]int{bobToken: http.StatusForbidden, "": http.StatusSeeOther} {
			p := offsitePanel()
			rec, _ := request(panelHandler(p), tt.method, "/admin/offsite"+tt.path, token, tt.form, nil)
			if rec.Code != want || len(p.tasks) != 0 || strings.Contains(rec.Body.String(), "my-bucket") || strings.Contains(rec.Body.String(), "old-smp") {
				t.Errorf("%s %s %v as %q: %d, asked for %q; want a bare %d", tt.method, tt.path, tt.form, token, rec.Code, p.tasks, want)
			}
		}
	}
	big := storageForm("secret", strings.Repeat("x", maxForm))
	for _, path := range []string{"", "/change", "/older/restore", "/older/delete"} {
		p := offsitePanel()
		if rec, _ := request(panelHandler(p), "POST", "/admin/offsite"+path, goodToken, big, nil); rec.Code != 400 || len(p.tasks) != 0 {
			t.Errorf("%s with a big form: %d, asked for %q; want 400 and nothing", path, rec.Code, p.tasks)
		}
	}
}
