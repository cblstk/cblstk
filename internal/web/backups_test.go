package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The fake panel's backup methods: they answer with f.backups and
// f.backupErr, and record each action in f.tasks.

func (f *fakePanel) Backups(ctx context.Context, by panel.Actor, id int64) (nodeapi.Backups, error) {
	if _, err := f.Server(ctx, by, id); err != nil {
		return nodeapi.Backups{}, err
	}
	return f.backups, f.backupsErr
}

func (f *fakePanel) BackUp(ctx context.Context, by panel.Actor, id int64) error {
	return f.backupTask(ctx, by, id, "backup %d", id)
}

func (f *fakePanel) OpenBackup(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) (io.ReadCloser, error) {
	if err := f.backupTask(ctx, by, id, "open %d %v", id, name); err != nil {
		return nil, err
	}
	if f.backupBody != nil {
		return io.NopCloser(f.backupBody), nil
	}
	return io.NopCloser(strings.NewReader("gzip bytes of " + name.String())), nil
}

func (f *fakePanel) Restore(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) error {
	return f.backupTask(ctx, by, id, "restore %d %v", id, name)
}

func (f *fakePanel) DeleteBackup(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) error {
	return f.backupTask(ctx, by, id, "delete %d %v", id, name)
}

func (f *fakePanel) backupTask(ctx context.Context, by panel.Actor, id int64, format string, args ...any) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	if f.backupErr != nil {
		return f.backupErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, fmt.Sprintf(format, args...))
	return nil
}

var (
	manualName = mustBackupName("20261215T103000Z-manual")
	autoName   = mustBackupName("20261214T030000Z-auto")
)

func mustBackupName(s string) nodeapi.BackupName {
	n, err := nodeapi.ParseBackupName(s)
	if err != nil {
		panic(err)
	}
	return n
}

func twoBackups() nodeapi.Backups {
	return nodeapi.Backups{List: []nodeapi.Backup{{Name: manualName, Size: 3 << 30}, {Name: autoName, Size: 5 << 20}}}
}

func TestBackupsView(t *testing.T) {
	owner, operator := panel.Actor{UserID: 2}, panel.Actor{UserID: 3}
	stopped := panel.Server{ID: 1, State: nodeapi.StateStopped, Role: panel.RoleOwner}
	running := panel.Server{ID: 1, State: nodeapi.StateRunning, Role: panel.RoleOwner}

	v := backupsView(owner, stopped, twoBackups(), panel.Copies{}, nil, backupNote{})
	if v.URL != "/servers/1/backups" || v.Refresh != "server-state from:body" || v.Task != "" || !v.CanBackUp || !v.Owner || len(v.Rows) != 2 {
		t.Fatalf("owner, stopped: %+v", v)
	}
	row := v.Rows[0]
	if row.Made.Text != "2026-12-15 10:30:00 UTC" || row.Kind != "manual" || row.Size != "3.0 GiB" || !row.CanRestore ||
		row.DownloadURL != "/servers/1/backups/20261215T103000Z-manual" ||
		row.RestoreURL != "/servers/1/backups/20261215T103000Z-manual/restore" ||
		row.DeleteURL != "/servers/1/backups/20261215T103000Z-manual/delete" {
		t.Errorf("row = %+v", row)
	}
	if v.Rows[1].Kind != "scheduled" || v.Rows[1].Size != "5.0 MiB" {
		t.Errorf("scheduled row = %+v", v.Rows[1])
	}

	running.Role = panel.RoleOperator
	v = backupsView(operator, running, twoBackups(), panel.Copies{}, nil, backupNote{})
	if v.Owner || !v.CanBackUp || v.Rows[0].CanRestore {
		t.Errorf("operator, running: %+v; want back up only", v)
	}
	stopped.Role = panel.RoleOperator
	if v = backupsView(operator, stopped, twoBackups(), panel.Copies{}, nil, backupNote{}); v.Owner {
		t.Errorf("operator, stopped: %+v; want no owner actions", v)
	}

	busy := twoBackups()
	busy.Task = nodeapi.TaskRestore
	v = backupsView(owner, stopped, busy, panel.Copies{}, nil, backupNote{})
	if v.Refresh != "every 2s, server-state from:body" || v.Task != "Restoring a backup..." || v.CanBackUp || v.Rows[0].CanRestore {
		t.Errorf("while a restore runs: %+v", v)
	}
	busy.Task = nodeapi.TaskInstall
	if v = backupsView(owner, stopped, busy, panel.Copies{}, nil, backupNote{}); v.Task != "Installing..." || v.CanBackUp {
		t.Errorf("while an install runs: %+v", v)
	}
	busy.Task = nodeapi.TaskContent
	if v = backupsView(owner, stopped, busy, panel.Copies{}, nil, backupNote{}); v.Task != "Downloading from Modrinth..." || v.CanBackUp {
		t.Errorf("while content is added: %+v", v)
	}
	busy.Task = nodeapi.TaskDelete
	if v = backupsView(owner, stopped, busy, panel.Copies{}, nil, backupNote{}); v.Task != "Deleting the server..." || v.CanBackUp {
		t.Errorf("while a delete runs: %+v", v)
	}
	v = backupsView(owner, panel.Server{ID: 1, State: nodeapi.StateStarting, Role: panel.RoleOwner}, twoBackups(), panel.Copies{}, nil, backupNote{})
	if v.CanBackUp || v.Rows[0].CanRestore {
		t.Errorf("while starting: %+v; want nothing enabled", v)
	}

	failed := twoBackups()
	failed.Last = nodeapi.LastTask{Task: nodeapi.TaskBackup, At: time.Date(2026, 12, 15, 9, 5, 0, 0, time.UTC), Failed: true}
	v = backupsView(owner, stopped, failed, panel.Copies{}, nil, backupNote{})
	if said(v.Last) != "The last backup failed, at 2026-12-15 09:05 UTC." || !v.LastFailed {
		t.Errorf("Last = %q, LastFailed = %t; want the failure", said(v.Last), v.LastFailed)
	}

	v = backupsView(owner, stopped, nodeapi.Backups{}, panel.Copies{}, errors.New("readdir /secret: denied"), backupNote{})
	if v.Error != "Backups are not available right now." || v.CanBackUp {
		t.Errorf("a failure: %+v", v)
	}

	v = backupsView(owner, stopped, twoBackups(), panel.Copies{}, nil, backupNote{confirm: &restoreAsk{name: manualName}, notice: templates.Sentence{{Text: "n"}}, err: "e"})
	if v.Confirm == nil || said(v.Confirm.Ask) != "Replace the world with the backup of 2026-12-15 10:30:00 UTC? Everything saved since then is lost." || v.Confirm.URL != "/servers/1/backups/20261215T103000Z-manual/restore" ||
		said(v.Notice) != "n" || v.Error != "e" {
		t.Errorf("a restore to confirm: %+v", v)
	}
}

// TestLastLine: how the last task ended, as the backups block says it.
func TestLastLine(t *testing.T) {
	at := time.Date(2026, 12, 15, 11, 2, 30, 0, time.UTC)
	tests := []struct {
		name string
		last nodeapi.LastTask
		want string
	}{
		{name: "no task yet", last: nodeapi.LastTask{}, want: ""},
		{name: "backup made", last: nodeapi.LastTask{Task: nodeapi.TaskBackup, Backup: manualName, At: at}, want: "Backed up at 2026-12-15 11:02 UTC."},
		{name: "restored", last: nodeapi.LastTask{Task: nodeapi.TaskRestore, Backup: manualName, At: at}, want: "Restored the backup of 2026-12-15 10:30:00 UTC, at 2026-12-15 11:02 UTC."},
		{name: "restored a copy", last: nodeapi.LastTask{Task: nodeapi.TaskRestore, At: at}, want: "Restored an off-site copy, at 2026-12-15 11:02 UTC."},
		{name: "backup failed", last: nodeapi.LastTask{Task: nodeapi.TaskBackup, Backup: manualName, At: at, Failed: true}, want: "The last backup failed, at 2026-12-15 11:02 UTC."},
		{name: "restore failed", last: nodeapi.LastTask{Task: nodeapi.TaskRestore, Backup: manualName, At: at, Failed: true}, want: "The last restore failed, at 2026-12-15 11:02 UTC."},
		{name: "installed", last: nodeapi.LastTask{Task: nodeapi.TaskInstall, At: at}, want: "Installed at 2026-12-15 11:02 UTC."},
		{name: "content", last: nodeapi.LastTask{Task: nodeapi.TaskContent, At: at}, want: "Added from Modrinth at 2026-12-15 11:02 UTC."},
		{name: "content failed", last: nodeapi.LastTask{Task: nodeapi.TaskContent, At: at, Failed: true}, want: "The last download from Modrinth failed, at 2026-12-15 11:02 UTC."},
		{name: "in another zone", last: nodeapi.LastTask{Task: nodeapi.TaskBackup, At: at.In(time.FixedZone("CET", 3600))}, want: "Backed up at 2026-12-15 11:02 UTC."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := said(lastLine(tt.last)); got != tt.want {
				t.Errorf("lastLine(%+v) = %q, want %q", tt.last, got, tt.want)
			}
		})
	}
}

func TestBackupsFragment(t *testing.T) {
	p := demoPanel()
	p.backups = twoBackups()
	p.backups.Task = nodeapi.TaskBackup
	rec, _ := serve(p, http.MethodGet, "/servers/1/backups", true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
		t.Fatalf("status %d, body %q; want only the fragment", rec.Code, body)
	}
	wantBody(t, body,
		`id="server-backups"`,
		`hx-get="/servers/1/backups" hx-trigger="every 2s, server-state from:body"`,
		`data-testid="backup-task">Backing up...</p>`,
		`href="/servers/1/backups/20261215T103000Z-manual"`,
		`2026-12-15 10:30:00 UTC`,
	)
	// The poll after the restore ended: it says so.
	p.backups.Task = nodeapi.TaskNone
	p.backups.Last = nodeapi.LastTask{Task: nodeapi.TaskRestore, Backup: manualName, At: time.Date(2026, 12, 15, 11, 2, 0, 0, time.UTC)}
	rec, _ = serve(p, http.MethodGet, "/servers/1/backups", true)
	if strings.Contains(rec.Body.String(), "every 2s") || strings.Contains(rec.Body.String(), "backup-failed") {
		t.Errorf("polls with no task, or reports a failure: %q", rec.Body.String())
	}
	wantBody(t, untimed(rec.Body.String()),
		`hx-get="/servers/1/backups" hx-trigger="server-state from:body"`,
		`<p class="notice" role="status" data-testid="backup-done">Restored the backup of 2026-12-15 10:30:00 UTC, at 2026-12-15 11:02 UTC.</p>`)
	p.backups.Last.Failed = true
	rec, _ = serve(p, http.MethodGet, "/servers/1/backups", true)
	wantBody(t, untimed(rec.Body.String()),
		`<p class="error" data-testid="backup-failed">The last restore failed, at 2026-12-15 11:02 UTC.</p>`)
	p.backupsErr = errors.New("readdir /secret/backups: denied")
	rec, logs := serve(p, http.MethodGet, "/servers/1/backups", true)
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "/secret") || !strings.Contains(logs, "/secret") {
		t.Errorf("a failure: status %d, body %q, logs %q; want a message, the cause only in the log", rec.Code, body, logs)
	}
	wantBody(t, rec.Body.String(), `data-testid="backup-error">Backups are not available right now.</p>`)
	p.backupsErr = fmt.Errorf("server 1: %w", panel.ErrForbidden)
	if rec, _ := serve(p, http.MethodGet, "/servers/1/backups", true); rec.Code != http.StatusForbidden {
		t.Errorf("a viewer: status %d, want 403", rec.Code)
	}
	if rec, _ := serve(p, http.MethodGet, "/servers/9/backups", true); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown server: status %d, want 404", rec.Code)
	}
}

// backupRequest posts form to path as alice (an admin) or bob, with htmx.
func backupRequest(p *fakePanel, token, method, path string, form url.Values, htmx bool) (*http.Response, string, string) {
	header := http.Header{}
	if htmx {
		header.Set("HX-Request", "true")
	}
	h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
	rec, logs := request(h, method, path, token, form, header)
	return rec.Result(), rec.Body.String(), logs
}

// TestBackupsTab checks which boxes each kind of user has on the tab.
func TestBackupsTab(t *testing.T) {
	list, schedule, copying := "Backups", "Schedule", "Off-site copies"
	for _, tt := range []struct {
		name    string
		role    panel.Role
		storage bool
		want    []string
	}{
		{"operator", panel.RoleOperator, true, []string{list}},
		{"owner", panel.RoleOwner, true, []string{list, schedule, copying}},
		{"owner without a storage", panel.RoleOwner, false, []string{list, schedule}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(tt.role)
			p.copies.On = tt.storage
			rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/backups", false)
			if got := boxes(t, rec.Body); !slices.Equal(got, tt.want) {
				t.Errorf("boxes %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBackupsTab_Notices checks that what a change did is said once, in its own box: a
// task that was started is said by the line about it.
func TestBackupsTab_Notices(t *testing.T) {
	for _, tt := range []struct {
		path string
		form url.Values
		want map[string]string // each notice there is
	}{
		{"backups", nil, map[string]string{"backup-task": "Backing up..."}},
		{"backups/" + manualName.String() + "/restore", url.Values{"confirm": {"yes"}}, map[string]string{"backup-task": "Backing up..."}},
		{"offsite", url.Values{"on": {"false"}}, map[string]string{"backup-task": "Backing up...", "copying-notice": "Backups of this server are no longer copied off-site. The copies that are there stay."}},
		{"settings", url.Values{"backup_every_h": {"6"}, "backup_keep": {"3"}}, map[string]string{"backup-task": "Backing up...", "schedule-notice": "Saved."}},
	} {
		p := fabricPanel("")
		p.copies.On, p.backups = true, twoBackups()
		p.backups.Task = nodeapi.TaskBackup // as the node says at once
		rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/"+tt.path, goodToken, tt.form, nil)
		got := map[string]string{}
		page := find(parse(t, rec.Body), func(n *html.Node) bool { return n.Data == "main" })[0]
		for _, n := range find(page, func(n *html.Node) bool { return attr(n, "role") == "status" }) {
			got[attr(n, "data-testid")] = spoken(n)
		}
		if !maps.Equal(got, tt.want) {
			t.Errorf("%s: says %q, want %q", tt.path, got, tt.want)
		}
	}
}

// TestBackups_KeepFocus checks that what can have the keyboard's focus in the block has
// an id of its own, by which htmx gives it back after a refresh, and that a button that
// can't be used right now is not disabled, which would lose it.
func TestBackups_KeepFocus(t *testing.T) {
	for _, task := range []nodeapi.Task{nodeapi.TaskNone, nodeapi.TaskBackup} {
		p := copiedPanel()
		p.servers[1].State, p.backups.Task = nodeapi.StateStopped, task
		rec, _ := serve(p, http.MethodGet, "/servers/2/backups", true)
		body := rec.Body.String()
		ids := map[string]bool{}
		for _, n := range find(parse(t, strings.NewReader(body)), func(n *html.Node) bool { return slices.Contains([]string{"a", "button", "summary"}, n.Data) }) {
			if id := attr(n, "id"); id == "" || ids[id] {
				t.Errorf("%q has the id %q, which is none or not its own", spoken(n), id)
			}
			ids[attr(n, "id")] = true
			if slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "disabled" }) {
				t.Errorf("%q is disabled", spoken(n))
			}
		}
		wantButtons(t, body, map[bool]string{true: "Back up now", false: "Back up now (off)"}[task == nodeapi.TaskNone])
	}
}

// TestRestoreConfirm_InSight checks that the question before a restore takes the focus:
// it is above a list that can be long. The focus isn't on the button.
func TestRestoreConfirm_InSight(t *testing.T) {
	for _, htmx := range []bool{true, false} {
		p := fabricPanel("")
		p.backups = twoBackups()
		_, body, _ := backupRequest(p, goodToken, http.MethodPost, "/servers/1/backups/"+manualName.String()+"/restore", nil, htmx)
		asks := byTestID(parse(t, strings.NewReader(body)), "restore-confirm")
		if len(asks) != 1 {
			t.Fatalf("%d questions", len(asks))
		}
		first := find(asks[0], func(n *html.Node) bool {
			return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "autofocus" })
		})
		if len(first) != 1 || first[0].Data != "p" || attr(first[0], "tabindex") != "-1" || !strings.Contains(spoken(first[0]), "?") {
			t.Errorf("htmx %t: %d elements take the focus, want the question", htmx, len(first))
		}
	}
}

func TestBackupActions(t *testing.T) {
	confirm := url.Values{"confirm": {"yes"}}
	tests := []struct {
		name      string
		path      string
		form      url.Values
		htmx      bool
		wantTasks string
		wantBody  []string
	}{
		{name: "back up", path: "/servers/1/backups", htmx: true, wantTasks: "[backup 1]", wantBody: []string{`id="server-backups"`}},
		{name: "back up without JavaScript", path: "/servers/1/backups", wantTasks: "[backup 1]", wantBody: []string{"<html", `id="server-backups"`}},
		{
			name: "restore asks first", path: "/servers/2/backups/20261215T103000Z-manual/restore", htmx: true, wantTasks: "[]",
			wantBody: []string{`data-testid="restore-confirm"`, `name="confirm" value="yes"`, `action="/servers/2/backups/20261215T103000Z-manual/restore"`},
		},
		{
			name: "restore, confirmed", path: "/servers/2/backups/20261215T103000Z-manual/restore", form: confirm, htmx: true,
			wantTasks: "[restore 2 20261215T103000Z-manual]", wantBody: []string{`id="server-backups"`},
		},
		{
			name: "delete", path: "/servers/1/backups/20261214T030000Z-auto/delete", htmx: true,
			wantTasks: "[delete 1 20261214T030000Z-auto]", wantBody: []string{`data-testid="backup-notice">Deleted the backup of 2026-12-14 03:00:00 UTC.</p>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.backups = twoBackups()
			res, body, _ := backupRequest(p, goodToken, http.MethodPost, tt.path, tt.form, tt.htmx)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status %d, want 200", res.StatusCode)
			}
			if got := fmt.Sprint(p.tasks); got != tt.wantTasks {
				t.Errorf("panel calls = %s, want %s", got, tt.wantTasks)
			}
			wantBody(t, untimed(body), tt.wantBody...)
			if tt.htmx && strings.Contains(body, "<html") {
				t.Errorf("htmx got the whole page")
			}
		})
	}
}

// TestBackupActions_Refused checks the answers to a backup action the
// panel or node refused, and that only admins see a failure's cause.
func TestBackupActions_Refused(t *testing.T) {
	restore := "/servers/2/backups/20261215T103000Z-manual/restore"
	tests := []struct {
		name     string
		token    string
		path     string
		err      error
		wantCode int
		wantBody string
	}{
		{name: "too weak a role", token: bobToken, path: restore, err: fmt.Errorf("server 2: %w", panel.ErrForbidden), wantCode: http.StatusForbidden},
		{name: "no role", token: bobToken, path: "/servers/2/backups", err: fmt.Errorf("server 2: %w", panel.ErrNotFound), wantCode: http.StatusNotFound},
		{
			name: "running", token: bobToken, path: restore, err: fmt.Errorf("restore: %w", nodeapi.ErrRunning),
			wantCode: http.StatusOK, wantBody: `data-testid="backup-error">Could not restore: the server is running: stop it first.</p>`,
		},
		{
			name: "busy", token: bobToken, path: "/servers/2/backups", err: fmt.Errorf("back up: %w", nodeapi.ErrBusy),
			wantCode: http.StatusOK, wantBody: `data-testid="backup-error">Could not back up: the server is busy: try again in a minute.</p>`,
		},
		{
			name: "gone", token: bobToken, path: "/servers/2/backups/20261215T103000Z-manual/delete", err: fmt.Errorf("delete: %w", nodeapi.ErrNoBackup),
			wantCode: http.StatusOK, wantBody: `data-testid="backup-error">Could not delete: that backup is gone.</p>`,
		},
		{
			name: "other failure", token: bobToken, path: "/servers/2/backups", err: errors.New("mkdir /secret: denied"),
			wantCode: http.StatusOK, wantBody: `data-testid="backup-error">Could not back up: internal error.</p>`,
		},
		{
			name: "other failure for an admin", token: goodToken, path: "/servers/2/backups", err: errors.New("mkdir /secret: denied"),
			wantCode: http.StatusOK, wantBody: `data-testid="backup-error">Could not back up: mkdir /secret: denied</p>`,
		},
		{name: "not a backup name", token: goodToken, path: "/servers/2/backups/..%2Fx/delete", wantCode: http.StatusNotFound},
		{name: "an odd backup name", token: goodToken, path: "/servers/2/backups/20261215T103000Z-weekly/restore", wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.backupErr = tt.err
			res, body, logs := backupRequest(p, tt.token, http.MethodPost, tt.path, url.Values{"confirm": {"yes"}}, true)
			if res.StatusCode != tt.wantCode {
				t.Fatalf("status %d, want %d", res.StatusCode, tt.wantCode)
			}
			wantBody(t, body, tt.wantBody)
			if tt.token != goodToken && strings.Contains(body, "/secret") {
				t.Errorf("the cause reached a user who is not an admin: %q", body)
			}
			if tt.wantCode == http.StatusOK && !strings.Contains(logs, tt.err.Error()) {
				t.Errorf("logs = %q, want the cause", logs)
			}
		})
	}
}

func TestBackupDownload(t *testing.T) {
	p := demoPanel()
	res, body, logs := backupRequest(p, goodToken, http.MethodGet, "/servers/1/backups/20261215T103000Z-manual", nil, false)
	if res.StatusCode != http.StatusOK || body != "gzip bytes of 20261215T103000Z-manual" || strings.Contains(logs, "download") {
		t.Fatalf("status %d, body %q, logs %q", res.StatusCode, body, logs)
	}
	for header, want := range map[string]string{
		"Content-Type":           "application/gzip",
		"Content-Disposition":    `attachment; filename=demo-20261215T103000Z-manual.tar.gz`,
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "no-store",
	} {
		if got := res.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}

	tests := []struct {
		name string
		path string
		err  error
		want int
	}{
		{name: "not a backup name", path: "/servers/1/backups/..%2F..%2Fcblstk.db", want: http.StatusNotFound},
		{name: "no such backup", path: "/servers/1/backups/20261215T103000Z-manual", err: fmt.Errorf("open: %w", nodeapi.ErrNoBackup), want: http.StatusNotFound},
		{name: "too weak a role", path: "/servers/1/backups/20261215T103000Z-manual", err: fmt.Errorf("server 1: %w", panel.ErrForbidden), want: http.StatusForbidden},
		{name: "unknown server", path: "/servers/9/backups/20261215T103000Z-manual", want: http.StatusNotFound},
		{name: "the node fails", path: "/servers/1/backups/20261215T103000Z-manual", err: errors.New("disk on fire"), want: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.backupErr = tt.err
			res, _, _ := backupRequest(p, goodToken, http.MethodGet, tt.path, nil, false)
			if res.StatusCode != tt.want {
				t.Errorf("status %d, want %d", res.StatusCode, tt.want)
			}
		})
	}
}

func TestBackups_ByRole(t *testing.T) {
	tests := []struct {
		role      panel.Role
		wantOwner bool
	}{
		{role: panel.RoleOperator},
		{role: panel.RoleOwner, wantOwner: true},
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			p := demoPanel()
			p.servers[0].Role = tt.role
			p.backups = twoBackups()
			rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/backups", false)
			body := rec.Body.String()
			if got := strings.Contains(body, `data-testid="backup-download"`); got != tt.wantOwner {
				t.Errorf("downloads shown = %t, want %t", got, tt.wantOwner)
			}
			if got := strings.Contains(body, `data-testid="backup-schedule"`); got != tt.wantOwner {
				t.Errorf("schedule shown = %t, want %t", got, tt.wantOwner)
			}
		})
	}
}

func TestBackupDownloadCutShortIsLogged(t *testing.T) {
	// The headers are sent by then: all that is left is to log it.
	p := demoPanel()
	p.backupBody = io.MultiReader(strings.NewReader("half a "), iotest.ErrReader(errors.New("read: input/output error")))
	res, body, logs := backupRequest(p, goodToken, http.MethodGet, "/servers/1/backups/20261215T103000Z-manual", nil, false)
	if res.StatusCode != http.StatusOK || body != "half a " {
		t.Errorf("status %d, body %q; want the part that was read", res.StatusCode, body)
	}
	if !strings.Contains(logs, "download a backup") || !strings.Contains(logs, "input/output error") {
		t.Errorf("logs %q, want the cut download and why", logs)
	}
}

// TestBackupNews checks what a backup made by key says on any tab: that it runs, how it
// ended and why it couldn't be made, and nothing about what was before.
func TestBackupNews(t *testing.T) {
	const address = "/servers/1/backups?on=head"
	last := nodeapi.LastTask{Task: nodeapi.TaskBackup, Backup: manualName, At: time.Date(2026, 12, 15, 11, 2, 0, 0, time.UTC)}
	failed := last
	failed.Failed = true
	for _, tt := range []struct {
		name, method string
		give         nodeapi.Backups
		err          error // of the action
		readErr      error // of reading how it goes
		want         map[string]string
		polls        bool
	}{
		{"begun", http.MethodPost, nodeapi.Backups{Task: nodeapi.TaskBackup, Last: last}, nil, nil, map[string]string{"backup-task": "Backing up..."}, true},
		{"goes on", http.MethodGet, nodeapi.Backups{Task: nodeapi.TaskBackup}, nil, nil, map[string]string{"backup-task": "Backing up..."}, true},
		{"done", http.MethodGet, nodeapi.Backups{Last: last}, nil, nil, map[string]string{"backup-done": "Backed up at 2026-12-15 11:02 UTC."}, false},
		{"failed", http.MethodGet, nodeapi.Backups{Last: failed}, nil, nil, map[string]string{"backup-failed": "The last backup failed, at 2026-12-15 11:02 UTC."}, false},
		{"refused", http.MethodPost, nodeapi.Backups{Last: last}, nodeapi.ErrBusy, nil, map[string]string{"backup-error": "Could not back up: the server is busy: try again in a minute."}, false},
		{"refused, as one runs", http.MethodPost, nodeapi.Backups{Task: nodeapi.TaskBackup}, nodeapi.ErrBusy, nil,
			map[string]string{"backup-error": "Could not back up: the server is busy: try again in a minute.", "backup-task": "Backing up..."}, true},
		{"node down", http.MethodGet, nodeapi.Backups{}, nil, errors.New("read /secret"), map[string]string{"backup-error": "Backups are not available right now."}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOperator)
			p.backups, p.backupErr, p.backupsErr = tt.give, tt.err, tt.readErr
			p.copiesErr = errors.New("the storage is not what this is about")
			res, body, _ := backupRequest(p, bobToken, tt.method, address, url.Values{}, true)
			if res.StatusCode != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, "/secret") {
				t.Fatalf("status %d, body %q; want only the news, without a cause", res.StatusCode, body)
			}
			doc := parse(t, strings.NewReader(body))
			news := byTestID(doc, "backup-news")
			if len(news) != 1 || attr(news[0], "id") != "backup-news" {
				t.Fatalf("%d places for the news, want the one that it replaces: %q", len(news), body)
			}
			got := map[string]string{}
			for _, n := range find(news[0], func(n *html.Node) bool { return strings.HasPrefix(attr(n, "data-testid"), "backup-") && n != news[0] }) {
				got[attr(n, "data-testid")] = spoken(n)
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("says %q, want %q", got, tt.want)
			}
			if polls := attr(news[0], "hx-get") == address && attr(news[0], "hx-trigger") == "every 2s"; polls != tt.polls {
				t.Errorf("asks how it goes: %t, want %t", polls, tt.polls)
			}
		})
	}
	p := fabricPanel(panel.RoleViewer)
	p.backupErr = panel.ErrForbidden
	if res, _, _ := backupRequest(p, bobToken, http.MethodPost, address, url.Values{}, true); res.StatusCode != http.StatusForbidden {
		t.Errorf("a viewer: status %d, want 403", res.StatusCode)
	}
	if _, body, _ := backupRequest(fabricPanel(panel.RoleOperator), bobToken, http.MethodPost, address, url.Values{}, false); !strings.Contains(body, "<html") {
		t.Error("without htmx: no whole page")
	}
}
