package panel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// inbox is where the alerts of a fixture go: it has each as "<host>: <text>",
// for ntfy topics.
type inbox struct {
	mu     sync.Mutex
	got    []string
	answer map[string]http.HandlerFunc // by host; 200 without one
}

func (in *inbox) RoundTrip(r *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	in.mu.Lock()
	in.got = append(in.got, r.URL.Host+": "+string(body))
	answer := in.answer[r.URL.Host]
	in.mu.Unlock()
	rec := httptest.NewRecorder()
	if answer != nil {
		answer(rec, r)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

// take returns what has come since the last take, once nothing is on its way
// any more. Only the order at each host is certain, so they are sorted by host.
func (in *inbox) take() []string {
	synctest.Wait()
	in.mu.Lock()
	defer in.mu.Unlock()
	got := in.got
	in.got = nil
	slices.SortStableFunc(got, func(a, b string) int {
		hostA, _, _ := strings.Cut(a, ":")
		hostB, _, _ := strings.Cut(b, ":")
		return strings.Compare(hostA, hostB)
	})
	return got
}

// withInbox has f's alerts go to an inbox, for an ntfy topic at each host.
func withInbox(t *testing.T, f *fixture, hosts ...string) *inbox {
	t.Helper()
	in := &inbox{answer: map[string]http.HandlerFunc{}}
	f.svc.alerts.client.Transport = in
	for _, host := range hosts {
		addTopic(t, f, host)
	}
	return in
}

func addTopic(t *testing.T, f *fixture, host string) {
	t.Helper()
	target, err := alert.ParseNtfy("https://"+host+"/s3cret", "tk_s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddAlertTarget(t.Context(), CLI, "on "+host, target); err != nil {
		t.Fatal(err)
	}
}

func wantAlerts(t *testing.T, in *inbox, step string, want ...string) {
	t.Helper()
	if got := in.take(); !slices.Equal(got, want) {
		t.Errorf("%s: got alerts\n%q\nwant\n%q", step, got, want)
	}
}

func TestCrashAlerts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedOther)
		in := withInbox(t, f, "a.example", "b.example")
		crash := func(id int64, from nodeapi.State, code int) {
			ev := event(id, from, nodeapi.StateCrashed, 0)
			ev.ExitCode = code
			f.node.emit(ev)
		}
		start := func(to ...nodeapi.State) {
			from := nodeapi.StateCrashed
			for _, state := range to {
				f.node.emit(event(1, from, state, 0))
				from = state
			}
		}

		start(nodeapi.StateStarting, nodeapi.StateRunning, nodeapi.StateStopping, nodeapi.StateStopped)
		wantAlerts(t, in, "an ordinary run")
		crash(1, nodeapi.StateRunning, 137)
		wantAlerts(t, in, "a crash", "a.example: demo crashed with exit code 137.", "b.example: demo crashed with exit code 137.")
		start(nodeapi.StateStarting)
		crash(1, nodeapi.StateStarting, 1)
		wantAlerts(t, in, "a crash at the next start")
		crash(2, nodeapi.StateRunning, 1)
		wantAlerts(t, in, "another server's", "a.example: another crashed with exit code 1.", "b.example: another crashed with exit code 1.")
		start(nodeapi.StateStarting, nodeapi.StateRunning)
		wantAlerts(t, in, "it runs again", "a.example: demo runs again after its crash.", "b.example: demo runs again after its crash.")
		crash(1, nodeapi.StateRunning, 2)
		wantAlerts(t, in, "a new crash", "a.example: demo crashed with exit code 2.", "b.example: demo crashed with exit code 2.")
		if f.logs.Len() != 0 {
			t.Errorf("logs: %s", f.logs)
		}
	})
}

func TestBackupAlerts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "a.example")
		failed := "a.example: " + alert.Message{Event: alert.BackupFailed, Server: "demo"}.Text()
		works := "a.example: " + alert.Message{Event: alert.BackupWorks, Server: "demo"}.Text()
		last := func(task nodeapi.Task, kind nodeapi.BackupKind, failed bool) nodeapi.LastTask {
			return nodeapi.LastTask{Task: task, Backup: backupAt(0, kind).Name, At: t0, Failed: failed}
		}
		steps := []struct {
			name string
			last nodeapi.LastTask
			want []string
		}{
			{name: "nothing yet"},
			{name: "it works", last: last(nodeapi.TaskBackup, nodeapi.BackupAuto, false)},
			{name: "one by hand fails", last: last(nodeapi.TaskBackup, nodeapi.BackupManual, true)},
			{name: "a restore of a scheduled one fails", last: last(nodeapi.TaskRestore, nodeapi.BackupAuto, true)},
			{name: "it fails", last: last(nodeapi.TaskBackup, nodeapi.BackupAuto, true), want: []string{failed}},
			{name: "it fails again", last: last(nodeapi.TaskBackup, nodeapi.BackupAuto, true)},
			{name: "one by hand works", last: last(nodeapi.TaskBackup, nodeapi.BackupManual, false)},
			{name: "it works again", last: last(nodeapi.TaskBackup, nodeapi.BackupAuto, false), want: []string{works}},
			{name: "and goes on to", last: last(nodeapi.TaskBackup, nodeapi.BackupAuto, false)},
		}
		for _, step := range steps {
			f.node.backups = map[int64]nodeapi.Backups{1: {Last: step.last}}
			f.svc.runSchedule(t.Context())
			wantAlerts(t, in, step.name, step.want...)
		}
	})
}

// One target that hangs keeps neither the server nor the other targets
// waiting, and gets its alerts in their order.
func TestAlertsDontWaitForEachOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "bad.example", "good.example")
		in.answer["bad.example"] = func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
		crashed, runs := ": demo crashed with exit code 0.", ": demo runs again after its crash."

		start := time.Now()
		f.node.emit(event(1, nodeapi.StateRunning, nodeapi.StateCrashed, 0))
		f.node.emit(event(1, nodeapi.StateStarting, nodeapi.StateRunning, 1))
		if waited := time.Since(start); waited != 0 {
			t.Errorf("the panel waited for %v", waited)
		}
		wantAlerts(t, in, "at once", "bad.example"+crashed, "good.example"+crashed, "good.example"+runs)
		time.Sleep(5 * time.Minute)
		b := "bad.example"
		wantAlerts(t, in, "in the end", b+crashed, b+crashed, b+runs, b+runs, b+runs)

		list, err := f.svc.AlertTargets(t.Context(), CLI)
		if err != nil || len(list) != 2 {
			t.Fatalf("AlertTargets = %v, %v", list, err)
		}
		if got := list[0].Last; got.Problem != "no answer in 10s" || got.At.IsZero() {
			t.Errorf("the last delivery to %s = %+v, want why it failed", list[0].Place, got)
		}
		if got := list[1].Last; got.Problem != "" || !got.At.Equal(start) {
			t.Errorf("the last delivery to %s = %+v, want it at %v", list[1].Place, got, start)
		}
		logs := f.logs.String()
		if strings.Count(logs, "level=WARN") != 2 || !strings.Contains(logs, "bad.example") || strings.Contains(logs, "s3cret") {
			t.Errorf("logs = %s, want the two failures and no secret", logs)
		}
	})
}

// A delivery that would go on for minutes ends with the panel.
func TestAlertsEndWithThePanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "bad.example")
		in.answer["bad.example"] = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
		f.node.emit(event(1, nodeapi.StateRunning, nodeapi.StateCrashed, 0))
		in.take()
		start := time.Now()
		close(f.node.events) // as the node does when it is closed
		<-f.svc.Done()
		if took := time.Since(start); took != 0 || f.logs.Len() != 0 {
			t.Errorf("it ended after %v and logged %q", took, f.logs)
		}
	})
}

func TestAlertTargets(t *testing.T) {
	f := newAccessFixture(t)
	withInbox(t, f)
	admin := Actor{UserID: 1, Admin: true}
	hook, err := alert.ParseJSON("https://ha.example/s3cret?k=s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddAlertTarget(t.Context(), admin, " Home <1> ", hook); err != nil {
		t.Fatal(err)
	}
	addTopic(t, f, "ntfy.sh")
	list, err := f.svc.AlertTargets(t.Context(), admin)
	want := []AlertTarget{
		{ID: 1, Name: "Home <1>", Kind: alert.JSON, Place: "ha.example"},
		{ID: 2, Name: "on ntfy.sh", Kind: alert.Ntfy, Place: "ntfy.sh"},
	}
	if err != nil || !slices.Equal(list, want) {
		t.Errorf("AlertTargets = %+v, %v; want %+v", list, err, want)
	}
	if err := f.svc.RemoveAlertTarget(t.Context(), admin, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveAlertTarget(t.Context(), admin, 1); !errors.Is(err, ErrNoAlertTarget) {
		t.Errorf("removing it again: %v, want ErrNoAlertTarget", err)
	}
	if err := f.svc.TestAlertTarget(t.Context(), admin, 1); !errors.Is(err, ErrNoAlertTarget) {
		t.Errorf("testing it: %v, want ErrNoAlertTarget", err)
	}
	if got := scalar(t, f.db, `SELECT group_concat(id || name) FROM alert_targets`); got != "2on ntfy.sh" {
		t.Errorf("left = %q", got)
	}
	audit := scalar(t, f.db, `SELECT group_concat(coalesce(user_id, 'cli') || '|' || action || '|' || detail, ', ' ORDER BY id) FROM audit_log`)
	if want := "1|alert_target_add|Home <1>, json ha.example, cli|alert_target_add|on ntfy.sh, ntfy ntfy.sh, 1|alert_target_remove|Home <1>"; audit != want {
		t.Errorf("audit rows = %q, want %q", audit, want)
	}
	for _, name := range []string{"", "  ", "a\nb", strings.Repeat("x", maxDisplayName+1)} {
		if err := f.svc.AddAlertTarget(t.Context(), admin, name, hook); !errors.Is(err, ErrAlertName) {
			t.Errorf("a target named %q: %v, want ErrAlertName", name, err)
		}
	}
}

func TestAlertsAreForAdmins(t *testing.T) {
	f := newAccessFixture(t)
	in := withInbox(t, f, "ntfy.sh")
	hook, _ := alert.ParseJSON("https://ha.example/")
	for _, name := range []string{"viewer", "operator", "owner"} {
		by := accessActors[name]
		_, listErr := f.svc.AlertTargets(t.Context(), by)
		_, botErr := f.svc.FindAlertBot(t.Context(), by, "1:abc")
		_, chatErr := f.svc.AddAlertChat(t.Context(), by, "x")
		for what, err := range map[string]error{
			"list": listErr, "find a bot": botErr, "add a chat": chatErr,
			"add":    f.svc.AddAlertTarget(t.Context(), by, "x", hook),
			"remove": f.svc.RemoveAlertTarget(t.Context(), by, 1),
			"test":   f.svc.TestAlertTarget(t.Context(), by, 1),
		} {
			if !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: %s = %v, want ErrForbidden", name, what, err)
			}
		}
	}
	if len(in.got) != 0 || scalar(t, f.db, `SELECT count(*) FROM alert_targets`) != "1" {
		t.Errorf("something happened: %q", in.got)
	}
}

func TestTestAlertTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		in := withInbox(t, f, "ntfy.sh")
		if err := f.svc.TestAlertTarget(t.Context(), CLI, 1); err != nil {
			t.Fatal(err)
		}
		wantAlerts(t, in, "a test", "ntfy.sh: "+alert.Message{Event: alert.Test}.Text())
		in.answer["ntfy.sh"] = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }
		err := f.svc.TestAlertTarget(t.Context(), CLI, 1)
		if message, ok := Refusal(err); !ok || message != "the alert did not arrive: 403 Forbidden" {
			t.Errorf("a test that fails says %q, %v", message, ok)
		}
		if list, err := f.svc.AlertTargets(t.Context(), CLI); err != nil || list[0].Last.Problem != "403 Forbidden" {
			t.Errorf("AlertTargets = %+v, %v; want the failure", list, err)
		}
	})
}

// telegramBot answers for Telegram: a bot that got messages.
func telegramBot(messages *string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot1:s3cret/getMe":
			_, _ = io.WriteString(w, `{"ok":true,"result":{"username":"my_bot"}}`)
		case "/bot1:s3cret/getUpdates":
			_, _ = io.WriteString(w, `{"ok":true,"result":[`+*messages+`]}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}
}

func TestAddAlertChat(t *testing.T) {
	message := func(chat int, name, text string) string {
		return fmt.Sprintf(`{"message":{"chat":{"id":%d,"first_name":%q},"text":%q}}`, chat, name, text)
	}
	for _, tt := range []struct{ name, chat, want string }{
		{name: "a chat", chat: "Anna", want: "1|Anna|telegram|my_bot|1:s3cret|42"},
		{name: "a chat whose name can't be shown", chat: "\u202e", want: "1|@my_bot|telegram|my_bot|1:s3cret|42"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			messages := message(66, "Mallory", "/start")
			withInbox(t, f).answer["api.telegram.org"] = telegramBot(&messages)
			f.svc.now = func() time.Time { return t0 }
			found, err := f.svc.FindAlertBot(t.Context(), CLI, "1:s3cret")
			if err != nil || found.Bot.Username != "my_bot" || len(found.Code) < 20 {
				t.Fatalf("FindAlertBot = %v, %v", found, err)
			}
			if again, err := f.svc.AddAlertChat(t.Context(), CLI, found.Code); !errors.Is(err, alert.ErrNoChat) || again != found {
				t.Errorf("before the code was sent: %v, %v; want ErrNoChat and the same bot", again, err)
			}
			messages += "," + message(42, tt.chat, "/start "+found.Code)
			if _, err := f.svc.AddAlertChat(t.Context(), CLI, "another code"); !errors.Is(err, ErrBotForgotten) {
				t.Errorf("another code: %v, want ErrBotForgotten", err)
			}
			if _, err := f.svc.AddAlertChat(t.Context(), CLI, found.Code); err != nil {
				t.Fatalf("AddAlertChat = %v", err)
			}
			if got := scalar(t, f.db, `SELECT concat_ws('|', id, name, kind, address, secret, chat) FROM alert_targets`); got != tt.want {
				t.Errorf("stored %q, want %q", got, tt.want)
			}
			if _, err := f.svc.AddAlertChat(t.Context(), CLI, found.Code); !errors.Is(err, ErrBotForgotten) {
				t.Errorf("the same code again: %v, want ErrBotForgotten", err)
			}
		})
	}
}

func TestAddAlertChat_Fails(t *testing.T) {
	f := newFixture(t)
	in := withInbox(t, f)
	in.answer["api.telegram.org"] = telegramBot(new(string))
	f.svc.now = func() time.Time { return t0 }
	if _, err := f.svc.FindAlertBot(t.Context(), CLI, "2:s3cret"); !errors.Is(err, alert.ErrToken) {
		t.Errorf("an unknown token: %v, want ErrToken", err)
	}
	found, err := f.svc.FindAlertBot(t.Context(), CLI, "1:s3cret")
	if err != nil {
		t.Fatal(err)
	}
	in.answer["api.telegram.org"] = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
	_, botErr := f.svc.FindAlertBot(t.Context(), CLI, "1:s3cret")
	again, chatErr := f.svc.AddAlertChat(t.Context(), CLI, found.Code)
	if again != found {
		t.Errorf("AddAlertChat = %v, want the bot to try again with", again)
	}
	for _, err := range []error{botErr, chatErr} {
		if message, ok := Refusal(err); !ok || message != "can't ask Telegram: 502 Bad Gateway" {
			t.Errorf("Refusal(%v) = %q, %v", err, message, ok)
		}
	}
	f.svc.now = func() time.Time { return t0.Add(botExpires) }
	if _, err := f.svc.AddAlertChat(t.Context(), CLI, found.Code); !errors.Is(err, ErrBotForgotten) {
		t.Errorf("after an hour: %v, want ErrBotForgotten", err)
	}
}

// A server that is gone by the time that its crash is reported.
func TestAlertOfAServerThatIsGone(t *testing.T) {
	f := newFixture(t, seedDemo)
	in := withInbox(t, f, "ntfy.sh")
	f.svc.report(context.Background(), 9, true, alert.Message{Event: alert.Crashed})
	if len(in.got) != 0 || !strings.Contains(f.logs.String(), "server not found") {
		t.Errorf("sent %q, logged %q", in.got, f.logs)
	}
}
