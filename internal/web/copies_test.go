package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) Copies(ctx context.Context, by panel.Actor, id int64) (panel.Copies, error) {
	if _, err := f.Server(ctx, by, id); err != nil {
		return panel.Copies{}, err
	}
	return f.copies, f.copiesErr
}

func (f *fakePanel) RestoreCopy(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName, passphrase string) error {
	if err := f.backupTask(ctx, by, id, "restore copy %d %v|%s", id, name, passphrase); err != nil {
		return err
	}
	return nil
}

func (f *fakePanel) DeleteCopy(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) error {
	return f.backupTask(ctx, by, id, "delete copy %d %v", id, name)
}

func (f *fakePanel) SwitchCopying(ctx context.Context, by panel.Actor, id int64, on bool) error {
	return f.backupTask(ctx, by, id, "copying %d %t", id, on)
}

// copiedPanel has, of server 2, a backup with a copy, one that waits, one that
// isn't copied, and a copy whose backup is gone, between the others in time.
func copiedPanel() *fakePanel {
	p := demoPanel()
	p.servers[1].Offsite = true
	p.backups = twoBackups()
	p.backups.List = append(p.backups.List, nodeapi.Backup{Name: mustBackupName("20261201T000000Z-auto"), Size: 1 << 20})
	const folder = "cblstk-abcdefghijklmnopqrst/2/"
	p.copies = panel.Copies{
		On: true,
		List: []panel.Copy{
			mustCopy(folder+"20261214T120000Z-manual.smp.tar.gz.age", 7<<20),
			mustCopy(folder+"20261214T030000Z-auto.smp.tar.gz.age", 5<<20),
		},
		Waiting: []nodeapi.BackupName{manualName},
	}
	return p
}

func TestBackupsView_Copies(t *testing.T) {
	p := copiedPanel()
	srv := p.servers[1]
	v := backupsView(panel.Actor{Admin: true}, srv, p.backups, p.copies, nil, backupNote{})
	var got []string
	for _, r := range v.Rows {
		got = append(got, fmt.Sprintf("%s %s %s: %s, here %t, there %t", r.Label, r.Kind, r.Size, r.Offsite, r.DownloadURL != "" && r.RestoreURL != "" && r.DeleteURL != "", r.RestoreCopyURL != "" && r.DeleteCopyURL != ""))
	}
	want := []string{
		"2026-12-15 10:30:00 UTC manual 3.0 GiB: waiting, here true, there false",
		"2026-12-14 12:00:00 UTC manual 7.0 MiB: copy only, here false, there true",
		"2026-12-14 03:00:00 UTC scheduled 5.0 MiB: copied, here true, there true",
		"2026-12-01 00:00:00 UTC scheduled 1.0 MiB: not copied, here true, there false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if v.Rows[1].RestoreCopyURL != "/servers/2/copies/20261214T120000Z-manual/restore" || v.Rows[1].DeleteCopyURL != "/servers/2/copies/20261214T120000Z-manual/delete" {
		t.Errorf("the copy's actions: %+v", v.Rows[1])
	}
	if !v.Offsite || v.Refresh != "every 30s, server-state from:body" {
		t.Errorf("Offsite %t, Refresh %q; want a look now and then while a backup waits", v.Offsite, v.Refresh)
	}
	// A refresh would take what is typed.
	if v = backupsView(panel.Actor{Admin: true}, srv, p.backups, p.copies, nil, backupNote{confirm: &restoreAsk{name: manualName}}); strings.Contains(v.Refresh, "every") {
		t.Errorf("Refresh %q while a restore is to be confirmed", v.Refresh)
	}
	if v = backupsView(panel.Actor{Admin: true}, srv, p.backups, panel.Copies{}, nil, backupNote{}); v.Offsite || len(v.Rows) != 3 || v.Rows[0].Offsite != "" {
		t.Errorf("without a storage: %+v", v)
	}
}

func TestBackupsPage_Copies(t *testing.T) {
	const actions, column, copying = `data-testid="copy-restore"`, `<th>Off-site</th>`, `action="/servers/2/offsite"`
	for role, want := range map[panel.Role][3]bool{
		panel.RoleOperator: {false, true, false}, panel.RoleOwner: {true, true, true},
	} {
		p := copiedPanel()
		p.servers[1].Role = role
		rec, _ := serveAs(bobToken, p, "GET", "/servers/2/backups", false)
		body := rec.Body.String()
		if got := [3]bool{strings.Contains(body, actions), strings.Contains(body, column), strings.Contains(body, copying)}; got != want {
			t.Errorf("%s: actions, column, switch = %v, want %v", role, got, want)
		}
	}

	p := copiedPanel()
	rec, _ := serve(p, "GET", "/servers/2/backups", false)
	wantBody(t, rec.Body.String(), `name="on" value="false"`)
	p.servers[1].Offsite = false
	rec, _ = serve(p, "GET", "/servers/2/backups", false)
	wantBody(t, rec.Body.String(), `name="on" value="true"`)

	p.copies = panel.Copies{}
	rec, _ = serve(p, "GET", "/servers/2/backups", false)
	if body := rec.Body.String(); strings.Contains(body, column) || strings.Contains(body, copying) {
		t.Error("the page speaks of copies without a storage")
	}

	p.copiesErr = errors.New("database on fire")
	rec, logs := serve(p, "GET", "/servers/2/backups", false)
	wantBody(t, rec.Body.String(), `data-testid="backup-error">Off-site copies are not available right now.`, "2026-12-15 10:30:00 UTC")
	if strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("logs %q; want the cause there only", logs)
	}
}

func TestCopyActions(t *testing.T) {
	const restore, remove = "/servers/2/copies/20261214T120000Z-manual/restore", "/servers/2/copies/20261214T120000Z-manual/delete"
	const asked = "[restore copy 2 20261214T120000Z-manual|]"
	yes := url.Values{"confirm": {"yes"}}
	tests := []struct {
		name      string
		token     string // alice's by default
		path      string
		form      url.Values
		err       error
		wantCode  int // 200 by default
		wantTasks string
		want      []string
		not       string
	}{
		{name: "restore asks first", path: restore, wantTasks: "[]", want: []string{`data-testid="restore-confirm"`, "with the off-site copy of 2026-12-14 12:00:00 UTC", `action="` + restore + `"`}, not: `name="passphrase"`},
		{name: "restore", path: restore, form: yes, wantTasks: asked, want: []string{"Restoring the off-site copy of 2026-12-14 12:00:00 UTC."}},
		{name: "with a passphrase", path: restore, form: url.Values{"confirm": {"yes"}, "passphrase": {s3cret}}, wantTasks: "[restore copy 2 20261214T120000Z-manual|" + s3cret + "]"},
		{
			name: "another passphrase", path: restore, form: url.Values{"confirm": {"yes"}, "passphrase": {s3cret}}, err: fmt.Errorf("restore: %w", offsite.ErrPassphrase), wantTasks: "[]",
			want: []string{`data-testid="backup-error">The copy was made with another passphrase.`, `data-testid="restore-confirm"`, `name="passphrase"`},
		},
		{name: "the storage is down", token: bobToken, path: restore, form: yes, err: fmt.Errorf("restore: %w: cblstk's log says why", panel.ErrStorage), wantTasks: "[]", want: []string{"Could not restore the copy: the off-site storage can&#39;t be used: cblstk&#39;s log says why."}},
		{name: "a copy that is gone", token: bobToken, path: restore, form: yes, err: fmt.Errorf("restore: %w", offsite.ErrNotFound), wantTasks: "[]", want: []string{"Could not restore the copy: that copy is gone."}},
		{name: "no storage any more", token: bobToken, path: remove, err: panel.ErrNoOffsite, wantTasks: "[]", want: []string{"Could not delete the copy: no storage is set up for off-site backups."}},
		{name: "running", token: bobToken, path: restore, form: yes, err: nodeapi.ErrRunning, wantTasks: "[]", want: []string{"stop it first."}},
		{name: "delete", path: remove, wantTasks: "[delete copy 2 20261214T120000Z-manual]", want: []string{"Deleted the off-site copy of 2026-12-14 12:00:00 UTC."}},
		{name: "too weak a role", token: bobToken, path: restore, form: yes, err: panel.ErrForbidden, wantCode: 403, wantTasks: "[]"},
		{name: "deleting with too weak a role", token: bobToken, path: remove, err: panel.ErrForbidden, wantCode: 403, wantTasks: "[]"},
		{name: "not a backup name", path: "/servers/2/copies/x/restore", wantCode: 404, wantTasks: "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := copiedPanel()
			p.servers[1].Role = panel.RoleOwner
			p.backupErr = tt.err
			token, code := tt.token, tt.wantCode
			if token == "" {
				token = goodToken
			}
			if code == 0 {
				code = http.StatusOK
			}
			res, body, logs := backupRequest(p, token, "POST", tt.path, orEmpty(tt.form), true)
			if got := fmt.Sprint(p.tasks); res.StatusCode != code || got != tt.wantTasks {
				t.Errorf("status %d, asked for %s; want %d and %s", res.StatusCode, got, code, tt.wantTasks)
			}
			wantBody(t, body, tt.want...)
			if tt.not != "" && strings.Contains(body, tt.not) {
				t.Errorf("body contains %q", tt.not)
			}
			if strings.Contains(body+logs, s3cret) {
				t.Errorf("the page or the log shows the passphrase: %s\n%s", body, logs)
			}
		})
	}
}

// Even the question before a restore is only for who may answer it.
func TestRestoreQuestion_OwnersOnly(t *testing.T) {
	for _, path := range []string{"/servers/2/copies/20261214T120000Z-manual/restore", "/servers/2/backups/20261215T103000Z-manual/restore"} {
		for role, want := range map[panel.Role]int{panel.RoleViewer: 403, panel.RoleOperator: 403, panel.RoleOwner: 200} {
			p := copiedPanel()
			p.servers[1].Role = role
			if res, _, _ := backupRequest(p, bobToken, "POST", path, url.Values{}, true); res.StatusCode != want {
				t.Errorf("%s as %s: %d, want %d", path, role, res.StatusCode, want)
			}
		}
	}
}

func TestSwitchCopying(t *testing.T) {
	tests := []struct {
		name     string
		token    string
		form     url.Values
		err      error
		wantCode int
		wantTask string
		want     string
	}{
		{name: "off", token: goodToken, form: url.Values{"on": {"false"}}, wantCode: 200, wantTask: "[copying 2 false]", want: "are no longer copied off-site"},
		{name: "on", token: goodToken, form: url.Values{"on": {"true"}}, wantCode: 200, wantTask: "[copying 2 true]", want: "are copied off-site now"},
		{name: "neither", token: goodToken, form: url.Values{}, wantCode: 400, wantTask: "[]"},
		{name: "too weak a role", token: bobToken, form: url.Values{"on": {"false"}}, err: panel.ErrForbidden, wantCode: 403, wantTask: "[]"},
		{name: "broken", token: goodToken, form: url.Values{"on": {"false"}}, err: errors.New("on fire"), wantCode: 500, wantTask: "[]"},
		{name: "no session", form: url.Values{"on": {"false"}}, wantCode: 303, wantTask: "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := copiedPanel()
			p.backupErr = tt.err
			rec, _ := request(panelHandler(p), "POST", "/servers/2/offsite", tt.token, tt.form, nil)
			if got := fmt.Sprint(p.tasks); rec.Code != tt.wantCode || got != tt.wantTask || strings.Contains(rec.Body.String(), "fire") {
				t.Errorf("status %d, asked for %s; want %d and %s", rec.Code, got, tt.wantCode, tt.wantTask)
			}
			wantBody(t, rec.Body.String(), tt.want)
		})
	}
	if rec, _ := request(panelHandler(copiedPanel()), "POST", "/servers/x/offsite", goodToken, url.Values{"on": {"true"}}, nil); rec.Code != 404 {
		t.Errorf("a bad id: %d, want 404", rec.Code)
	}
}
