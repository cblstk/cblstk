package web

import (
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// said is s as it reads without JavaScript.
func said(s templates.Sentence) string {
	var b strings.Builder
	for _, p := range s {
		b.WriteString(p.Text)
	}
	return b.String()
}

var timeTags = regexp.MustCompile(`<time datetime="[^"]*">|</time>`)

// untimed is body without the marks around its times, to look for sentences in it.
func untimed(body string) string { return timeTags.ReplaceAllString(body, "") }

var clockTime = regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d(:\d\d)?( UTC)?`)

// TestTimes checks that each time of day on a page is marked as one, for panel.js to say it
// in the browser's zone, and that the mark is the same time as the words.
func TestTimes(t *testing.T) {
	at := time.Date(2026, 12, 31, 23, 30, 15, 0, time.FixedZone("", 3600)) // 22:30 in UTC
	p := wholePanel()
	p.files.Entries[0].ModTime, p.files.Entries[1].ModTime = at, at
	p.backups.Last = nodeapi.LastTask{Task: nodeapi.TaskRestore, Backup: mustBackup("20261215T103000Z-manual"), At: at}
	p.targets = []panel.AlertTarget{
		{ID: 1, Name: "a", Kind: alert.Ntfy, Last: panel.Delivery{At: at}},
		{ID: 2, Name: "b", Kind: alert.Ntfy, Last: panel.Delivery{At: at, Problem: "403"}},
	}
	p.offsite.Last = panel.Delivery{At: at}
	a := &fakeAccounts{passkeys: []panel.Passkey{{ID: 3, Name: "phone", Added: at, LastUsed: at}}}
	older := url.Values{fieldCopy: {olderName}}
	const backup = "/servers/1/backups/20261215T103000Z-manual"
	tests := []struct {
		name, path string
		form       url.Values // nil for a GET
		want       string     // the times, as text
	}{
		{name: "files", path: "/servers/1/files", want: "2026-12-31 22:30 UTC, 2026-12-31 22:30 UTC"},
		{name: "backups", path: "/servers/1/backups", want: "2026-12-15 10:30:00 UTC, 2026-12-31 22:30 UTC, 2026-12-15 10:30:00 UTC"},
		{name: "a restore's question", path: backup + "/restore", form: url.Values{}, want: "2026-12-15 10:30:00 UTC, 2026-12-31 22:30 UTC, 2026-12-15 10:30:00 UTC, 2026-12-15 10:30:00 UTC"},
		{name: "a deleted backup", path: backup + "/delete", form: url.Values{}, want: "2026-12-15 10:30:00 UTC, 2026-12-15 10:30:00 UTC, 2026-12-31 22:30 UTC, 2026-12-15 10:30:00 UTC"},
		{name: "alerts", path: "/admin/alerts", want: "2026-12-31 22:30 UTC, 2026-12-31 22:30 UTC"},
		{name: "storage", path: "/admin/offsite", want: "2026-12-31 22:30 UTC"},
		{name: "a question about an orphaned copy", path: "/admin/offsite/older/restore", form: older, want: "2026-12-14 03:00:00 UTC"},
		{name: "a deleted orphaned copy", path: "/admin/offsite/older/delete", form: older, want: "2026-12-14 03:00:00 UTC, 2026-12-14 03:00:00 UTC"},
		{name: "passkeys, by day", path: "/account", want: "2026-12-31, 2026-12-31"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method := http.MethodGet
			if tt.form != nil {
				method = http.MethodPost
			}
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, a, log) }
			rec, _ := request(h, method, tt.path, goodToken, tt.form, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			var got []string
			for n := range parse(t, rec.Body).Descendants() {
				switch marked := n.Parent != nil && n.Parent.Data == "time"; {
				case n.Type != html.TextNode:
				case marked:
					got = append(got, n.Data)
					wantSameTime(t, attr(n.Parent, "datetime"), n.Data)
				case clockTime.MatchString(n.Data):
					t.Errorf("a time that isn't marked: %q", n.Data)
				}
			}
			if strings.Join(got, ", ") != tt.want {
				t.Errorf("times %q, want %q", strings.Join(got, ", "), tt.want)
			}
		})
	}
}

// wantSameTime checks that machine, which a script reads, is the time that words say.
func wantSameTime(t *testing.T, machine, words string) {
	t.Helper()
	at, err := time.Parse(time.RFC3339, machine)
	if err != nil || !strings.HasSuffix(machine, "Z") || !strings.HasPrefix(at.Format(time.DateTime), strings.TrimSuffix(words, " UTC")) {
		t.Errorf("%q is marked as %q", words, machine)
	}
}
