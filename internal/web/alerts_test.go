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

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) AlertTargets(_ context.Context, by panel.Actor) ([]panel.AlertTarget, error) {
	if !by.Admin {
		return nil, panel.ErrForbidden
	}
	return f.targets, f.targetsErr
}

// alerts records a change to where alerts go, by an admin.
func (f *fakePanel) alerts(by panel.Actor, format string, args ...any) error {
	if !by.Admin {
		return panel.ErrForbidden
	}
	f.tasks = append(f.tasks, fmt.Sprintf(format, args...))
	return f.alertErr
}

func (f *fakePanel) AddAlertTarget(_ context.Context, by panel.Actor, name string, t alert.Target) error {
	return f.alerts(by, "add %s|%s|%s|%s", name, t.Kind, t.Address, t.Secret)
}

func (f *fakePanel) RemoveAlertTarget(_ context.Context, by panel.Actor, id int64) error {
	return f.alerts(by, "remove %d", id)
}

func (f *fakePanel) TestAlertTarget(_ context.Context, by panel.Actor, id int64) error {
	return f.alerts(by, "test %d", id)
}

var waitingBot = panel.AlertBot{Bot: alert.Bot{Username: "my_bot"}, Code: "C0DE"}

func (f *fakePanel) FindAlertBot(_ context.Context, by panel.Actor, token string) (panel.AlertBot, error) {
	if err := f.alerts(by, "bot %s", token); err != nil {
		return panel.AlertBot{}, err
	}
	return waitingBot, nil
}

func (f *fakePanel) AddAlertChat(_ context.Context, by panel.Actor, code string) (panel.AlertBot, error) {
	err := f.alerts(by, "chat %s", code)
	if err != nil && !errors.Is(err, panel.ErrBotForgotten) {
		return waitingBot, err
	}
	return panel.AlertBot{}, err
}

func (f *fakePanel) PushKey(_ context.Context, by panel.Actor) (string, error) {
	if !by.Admin {
		return "", panel.ErrForbidden
	}
	return "PU8L1C", nil
}

func (f *fakePanel) AlertBrowsers(_ context.Context, by panel.Actor) ([]panel.AlertBrowser, error) {
	if !by.Admin {
		return nil, panel.ErrForbidden
	}
	return f.browsers, nil
}

func (f *fakePanel) AddAlertBrowser(_ context.Context, by panel.Actor, name string, b alert.Browser) error {
	return f.alerts(by, "add browser %s|%s|%d", name, b.Address, len(b.Auth))
}

func (f *fakePanel) RemoveAlertBrowser(_ context.Context, by panel.Actor, id int64) error {
	return f.alerts(by, "remove browser %d", id)
}

func (f *fakePanel) TestAlertBrowser(_ context.Context, by panel.Actor, id int64) error {
	return f.alerts(by, "test browser %d", id)
}

// subscription is what a browser says; its key is the one in RFC 8291's example.
const subscription = `{"endpoint":"https://push.example/s3cret","expirationTime":null,"keys":{` +
	`"p256dh":"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4","auth":"BTBZMqHH6r4Tts7J_aSIgg"}}`

func alertsPanel() *fakePanel {
	p := demoPanel()
	at := time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC)
	p.targets = []panel.AlertTarget{
		{ID: 1, Name: "<b>Anna</b>", Kind: alert.Telegram, Place: "@my_bot"},
		{ID: 2, Name: "phone", Kind: alert.Ntfy, Place: "ntfy.sh", Last: panel.Delivery{At: at}},
		{ID: 5, Name: "n8n", Kind: alert.JSON, Place: "n8n.example", Last: panel.Delivery{At: at, Problem: "403 <Forbidden>"}},
	}
	p.browsers = []panel.AlertBrowser{
		{ID: 1, Name: "<i>phone</i>", Place: "push.example", User: "anna", Last: panel.Delivery{At: at}},
		{ID: 2, Name: "old", Place: "push.example", User: "bob", Paused: true, Last: panel.Delivery{At: at, Problem: "x"}},
	}
	return p
}

func TestAlertsPage(t *testing.T) {
	rec, _ := serve(alertsPanel(), "GET", "/admin/alerts", false)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	wantBody(t, body,
		"<title>Alerts - Cobblestack</title>",
		"&lt;b&gt;Anna&lt;/b&gt;", "Telegram, @my_bot", "Nothing was sent since cblstk started.",
		"ntfy, ntfy.sh", "The last alert arrived on 2026-12-26 10:30 UTC.",
		"JSON, n8n.example", "The last alert, on 2026-12-26 10:30 UTC, did not arrive: 403 &lt;Forbidden&gt;.",
		`action="/admin/alerts/5/test"`, `action="/admin/alerts/5/remove"`,
		"&lt;i&gt;phone&lt;/i&gt;", "Browser of anna, push.example", `action="/admin/alerts/browsers/1/test"`, `action="/admin/alerts/browsers/1/remove"`,
		"Nothing is sent there: bob is disabled or no longer an admin.", `action="/admin/alerts/browsers/2/remove"`,
		`action="/admin/alerts/browsers"`, `data-push-key="PU8L1C"`, `src="/static/js/alerts.js"`,
		`action="/admin/alerts/telegram"`, `action="/admin/alerts/ntfy"`, `action="/admin/alerts/json"`,
	)
	for _, not := range []string{"admin-notice", "admin-error", "alert-bot", "/browsers/2/test"} {
		if strings.Contains(body, not) {
			t.Errorf("the plain page has %q", not)
		}
	}

	rec, _ = serve(demoPanel(), "GET", "/admin/alerts", false)
	wantBody(t, rec.Body.String(), "Alerts go nowhere yet.")
	users, _ := request(handlerWith(&fakeAccounts{}), "GET", "/admin/users", goodToken, nil, nil)
	wantBody(t, users.Body.String(), `<a href="/admin/alerts">`)

	broken := demoPanel()
	broken.targetsErr = errors.New("on fire")
	rec, logs := serve(broken, "GET", "/admin/alerts", false)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("without the list: %d, log %q; want 500 and the cause in the log only", rec.Code, logs)
	}
}

func TestAlertChanges(t *testing.T) {
	ntfy := url.Values{"name": {"My phone"}, "address": {"https://ntfy.sh/s3cret"}, "token": {"tk_s3cret"}}
	hook := url.Values{"name": {"n8n"}, "address": {"https://n8n.example/s3cret"}}
	bad := url.Values{"name": {"My phone"}, "address": {"http://ntfy.sh/s3cret"}, "token": {"tk_s3cret"}}
	bot := []string{"https://t.me/my_bot?start=C0DE", "https://t.me/my_bot?startgroup=C0DE", `value="C0DE"`, "@my_bot"}
	tests := []struct {
		name     string
		path     string
		form     url.Values
		err      error
		wantCode int
		wantTask string
		want     []string
	}{
		{name: "ntfy", path: "/ntfy", form: ntfy, wantCode: 200, wantTask: "add My phone|ntfy|https://ntfy.sh/s3cret|tk_s3cret", want: []string{"Alerts go to My phone now."}},
		{name: "JSON", path: "/json", form: hook, wantCode: 200, wantTask: "add n8n|json|https://n8n.example/s3cret|", want: []string{"Alerts go to n8n now."}},
		{name: "a bad address", path: "/ntfy", form: bad, wantCode: 400, want: []string{"Invalid address: use https://", `value="My phone"`}},
		{name: "a bad address for JSON", path: "/json", form: bad, wantCode: 400, want: []string{"Invalid address: use https://"}},
		{name: "a bad name", path: "/json", form: hook, err: fmt.Errorf("add: %w", panel.ErrAlertName), wantCode: 400, wantTask: "add n8n|json|https://n8n.example/s3cret|", want: []string{"The name must have 1 to", `value="n8n"`}},
		{name: "a browser", path: "/browsers", form: url.Values{"name": {"phone"}, "subscription": {subscription}}, wantCode: 200, wantTask: "add browser phone|https://push.example/s3cret|16", want: []string{"Alerts go to phone now."}},
		{name: "a browser that said nothing", path: "/browsers", form: url.Values{"name": {"phone"}}, wantCode: 400, want: []string{"The browser did not say where to send notifications.", `value="phone"`}},
		{name: "a test to a browser", path: "/browsers/2/test", wantCode: 200, wantTask: "test browser 2", want: []string{"took the test."}},
		{name: "remove a browser", path: "/browsers/2/remove", wantCode: 200, wantTask: "remove browser 2", want: []string{"Removed."}},
		{name: "a bot", path: "/telegram", form: url.Values{"token": {"1:s3cret"}}, wantCode: 200, wantTask: "bot 1:s3cret", want: bot},
		{name: "a bad token", path: "/telegram", form: url.Values{"token": {"1:s3cret"}}, err: alert.ErrToken, wantCode: 400, wantTask: "bot 1:s3cret", want: []string{"Invalid token."}},
		{name: "a chat", path: "/telegram/chat", form: url.Values{"code": {"C0DE"}}, wantCode: 200, wantTask: "chat C0DE", want: []string{"Alerts go to that chat now."}},
		{name: "no chat yet", path: "/telegram/chat", form: url.Values{"code": {"C0DE"}}, err: alert.ErrNoChat, wantCode: 400, wantTask: "chat C0DE", want: append(bot, "The bot has not got the code yet")},
		{name: "Telegram is down", path: "/telegram/chat", form: url.Values{"code": {"C0DE"}}, err: fmt.Errorf("%w: 502", panel.ErrTelegram), wantCode: 502, wantTask: "chat C0DE", want: append(bot, "Can&#39;t ask Telegram: 502.")},
		{name: "too late", path: "/telegram/chat", form: url.Values{"code": {"C0DE"}}, err: panel.ErrBotForgotten, wantCode: 400, wantTask: "chat C0DE", want: []string{"That took too long"}},
		{name: "a test", path: "/2/test", wantCode: 200, wantTask: "test 2", want: []string{"The test arrived."}},
		{name: "a test that fails", path: "/2/test", err: fmt.Errorf("%w: no answer in 10s", panel.ErrUndelivered), wantCode: 502, wantTask: "test 2", want: []string{"The alert did not arrive: no answer in 10s."}},
		{name: "remove", path: "/2/remove", wantCode: 200, wantTask: "remove 2", want: []string{"Removed."}},
		{name: "remove what is gone", path: "/2/remove", err: panel.ErrNoAlertTarget, wantCode: 404, wantTask: "remove 2", want: []string{"Alerts don&#39;t go there any more."}},
		{name: "broken", path: "/2/remove", err: errors.New("10.0.0.9 on fire"), wantCode: 500, wantTask: "remove 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := alertsPanel()
			p.alertErr = tt.err
			rec, logs := request(panelHandler(p), "POST", "/admin/alerts"+tt.path, goodToken, orEmpty(tt.form), nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode || strings.Join(p.tasks, ",") != tt.wantTask {
				t.Errorf("status %d, asked for %q; want %d and %q", rec.Code, p.tasks, tt.wantCode, tt.wantTask)
			}
			wantBody(t, body, tt.want...)
			if strings.Contains(body+logs, "s3cret") || strings.Contains(body, "10.0.0.9") {
				t.Errorf("the page or the log shows a secret or a cause: %s\n%s", body, logs)
			}
			if worked := tt.wantCode == 200; worked == strings.Contains(body, "admin-error") && tt.wantCode != 500 {
				t.Errorf("it worked: %v, but the page says otherwise", worked)
			}
		})
	}
}

func orEmpty(form url.Values) url.Values {
	if form == nil {
		return url.Values{}
	}
	return form
}

func TestAlertPages_Refused(t *testing.T) {
	good := url.Values{"name": {"x"}, "address": {"https://ntfy.sh/x"}, "token": {"1:a"}, "code": {"C0DE"}, "subscription": {subscription}}
	for _, tt := range []struct {
		method, path string
	}{
		{"GET", ""}, {"POST", "/ntfy"}, {"POST", "/json"}, {"POST", "/telegram"}, {"POST", "/telegram/chat"}, {"POST", "/1/test"}, {"POST", "/1/remove"},
		{"POST", "/browsers"}, {"POST", "/browsers/1/test"}, {"POST", "/browsers/1/remove"},
	} {
		for token, want := range map[string]int{bobToken: http.StatusForbidden, "": http.StatusSeeOther} {
			p := alertsPanel()
			rec, _ := request(panelHandler(p), tt.method, "/admin/alerts"+tt.path, token, good, nil)
			if rec.Code != want || len(p.tasks) != 0 || strings.Contains(rec.Body.String(), "my_bot") {
				t.Errorf("%s %s as %q: %d, asked for %q; want a bare %d", tt.method, tt.path, token, rec.Code, p.tasks, want)
			}
		}
	}
	big := url.Values{"token": {strings.Repeat("x", maxBrowserForm)}}
	for path, want := range map[string]int{"/telegram": 400, "/telegram/chat": 400, "/ntfy": 400, "/json": 400, "/browsers": 400, "/browsers/x/test": 404, "/x/test": 404, "/0/remove": 404} {
		p := alertsPanel()
		if rec, _ := request(panelHandler(p), "POST", "/admin/alerts"+path, goodToken, big, nil); rec.Code != want || len(p.tasks) != 0 {
			t.Errorf("%s: %d, asked for %q; want %d and nothing", path, rec.Code, p.tasks, want)
		}
	}
}

// What a browser needs before it can show alerts is there without a session,
// like every static file: it asks for a manifest without one.
func TestAlertAssets(t *testing.T) {
	for path, want := range map[string]string{
		"/worker.js": "text/javascript; charset=utf-8", "/static/js/alerts.js": "text/javascript; charset=utf-8",
		"/static/site.webmanifest": "application/manifest+json", "/static/icon-192.png": "image/png",
	} {
		rec, _ := request(panelHandler(demoPanel()), "GET", path, "", nil, nil)
		if got := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || got != want {
			t.Errorf("%s: %d, %q; want %q", path, rec.Code, got, want)
		}
	}
}
