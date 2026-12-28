package panel

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

// withMachine has f reach a new machine with SFTP, whatever its address.
func withMachine(f *fixture) *offsitetest.SFTP {
	m := offsitetest.NewSFTP()
	f.svc.offsite.client = offsite.Client{Dial: m.Dial, WorkFactor: cheap}
	return m
}

// machineAt is m as an admin types it in. Without a password, cblstk's own key is
// to log in.
func machineAt(t *testing.T, m *offsitetest.SFTP, host, password string) offsite.Target {
	t.Helper()
	target, err := offsite.ParseSFTP(host, "", m.User, m.Folder, password)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

// find is FindOffsiteMachine by an admin, which has to work.
func (f *fixture) find(t *testing.T, target offsite.Target) OffsiteMachine {
	t.Helper()
	found, err := f.svc.FindOffsiteMachine(t.Context(), CLI, target)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func fingerprint(m *offsitetest.SFTP) string { return ssh.FingerprintSHA256(m.HostKey.PublicKey()) }

func TestOffsiteMachine_Password(t *testing.T) {
	f := newFixture(t)
	m := withMachine(f)
	found := f.find(t, machineAt(t, m, "nas.lan", m.Password))
	if want := (OffsiteMachine{Code: found.Code, Place: "backups at nas.lan:22", Fingerprint: fingerprint(m)}); found != want || len(found.Code) < 20 {
		t.Errorf("found %+v, want %+v", found, want)
	}
	if tried, _ := m.Logins(); tried != 0 || f.query(t, `SELECT count(*) FROM offsite_target`) != "0" {
		t.Error("before anyone has confirmed the machine it gets the password, or is stored")
	}
	if again, err := f.svc.OffsiteMachine(CLI, found.Code); err != nil || again != found {
		t.Errorf("OffsiteMachine = %+v, %v; want the same", again, err)
	}
	if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, "another code", passphrase, 7); !errors.Is(err, ErrMachineForgotten) {
		t.Errorf("another code: %v, want ErrMachineForgotten", err)
	}
	if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, found.Code, passphrase, 7); err != nil {
		t.Fatal(err)
	}
	want := OffsiteTarget{Kind: offsite.SFTP, Address: "nas.lan:22", Folder: "backups", Username: "backup", Fingerprint: fingerprint(m), Keep: 7}
	if got, err := f.svc.Offsite(t.Context(), CLI); err != nil || got != want {
		t.Errorf("Offsite = %+v, %v; want %+v", got, err, want)
	}
	if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, found.Code, passphrase, 7); !errors.Is(err, ErrMachineForgotten) {
		t.Errorf("the same code again: %v, want ErrMachineForgotten", err)
	}
	if got := f.query(t, `SELECT action || ' ' || detail FROM audit_log`); got != "offsite_set sftp backups at nas.lan:22, keep 7" {
		t.Errorf("audit row = %q", got)
	}
}

// The line for the other machine stays the same until cblstk's key is stored,
// and after: whoever added it needn't do so again.
func TestOffsiteMachine_Key(t *testing.T) {
	f := newFixture(t)
	m := withMachine(f)
	m.Password = ""
	first := f.find(t, machineAt(t, m, "nas.lan", ""))
	if !strings.HasPrefix(first.KeyLine, "ssh-ed25519 ") {
		t.Fatalf("the line for the other machine is %q", first.KeyLine)
	}
	message, ok := Refusal(f.svc.ConfirmOffsiteMachine(t.Context(), CLI, first.Code, passphrase, 7))
	if !ok || !strings.HasPrefix(message, "the off-site storage can't be used: ") || f.query(t, `SELECT count(*) FROM offsite_target`) != "0" {
		t.Errorf("before the machine knows the key: %q, %t", message, ok)
	}
	m.Key = first.KeyLine
	if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, first.Code, passphrase, 7); err != nil {
		t.Fatal(err)
	}
	if second := f.find(t, machineAt(t, m, "nas.lan", "")); second.KeyLine != first.KeyLine || second.Code == first.Code {
		t.Errorf("found again it is %+v, first %+v; want the same line and another code", second, first)
	}
	// A restart forgets all but what is stored.
	f.svc.offsite = newOffsiteState(t.Context())
	f.svc.offsite.client = offsite.Client{Dial: m.Dial, WorkFactor: cheap}
	if third := f.find(t, machineAt(t, m, "nas.lan", "")); third.KeyLine != first.KeyLine {
		t.Errorf("after a restart the line is %q, want %q", third.KeyLine, first.KeyLine)
	}
}

// A password that is stored goes to no other machine, and is no key.
func TestOffsiteMachine_KeyAfterPassword(t *testing.T) {
	f := newFixture(t)
	m := withMachine(f)
	found := f.find(t, machineAt(t, m, "nas.lan", m.Password))
	if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, found.Code, passphrase, 7); err != nil {
		t.Fatal(err)
	}
	if other := f.find(t, machineAt(t, m, "other.lan", "")); !strings.HasPrefix(other.KeyLine, "ssh-ed25519 ") {
		t.Errorf("without a password the line is %q, want that of a key", other.KeyLine)
	}
}

func TestOffsiteMachine_Fails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		m := withMachine(f)
		found := f.find(t, machineAt(t, m, "nas.lan", m.Password))
		for name, tt := range map[string]struct {
			dial func(context.Context, string, string) (net.Conn, error)
			want string
		}{
			"refused": {want: "the off-site storage can't be used: connection refused", dial: func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("connection refused")
			}},
			"no answer": {want: "the off-site storage can't be used: no answer in a minute", dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
		} {
			f.svc.offsite.client.Dial = tt.dial
			got, err := f.svc.FindOffsiteMachine(t.Context(), CLI, machineAt(t, m, "nas.lan", m.Password))
			if message, ok := Refusal(err); !ok || message != tt.want || got != (OffsiteMachine{}) {
				t.Errorf("%s: %+v, %q; want nothing and %q", name, got, message, tt.want)
			}
		}
		time.Sleep(machineExpires)
		if _, err := f.svc.OffsiteMachine(CLI, found.Code); !errors.Is(err, ErrMachineForgotten) {
			t.Errorf("after an hour: %v, want ErrMachineForgotten", err)
		}
	})
}

func TestOffsiteMachineIsForAdmins(t *testing.T) {
	f := newAccessFixture(t)
	m := withMachine(f)
	found := f.find(t, machineAt(t, m, "nas.lan", m.Password))
	f.svc.offsite.client.Dial = func(context.Context, string, string) (net.Conn, error) {
		t.Error("the machine is asked")
		return nil, errors.New("no")
	}
	for _, name := range []string{"viewer", "operator", "owner"} {
		by := accessActors[name]
		_, findErr := f.svc.FindOffsiteMachine(t.Context(), by, machineAt(t, m, "nas.lan", ""))
		_, seeErr := f.svc.OffsiteMachine(by, found.Code)
		for what, err := range map[string]error{
			"find": findErr, "see": seeErr, "confirm": f.svc.ConfirmOffsiteMachine(t.Context(), by, found.Code, passphrase, 7),
		} {
			if !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: %s = %v, want ErrForbidden", name, what, err)
			}
		}
	}
}

// Another machine at the same address gets nothing, and that is an alert, until
// an admin confirms it.
func TestCopyOffsite_AnotherMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "ntfy.sh")
		m := withMachine(f)
		found := f.find(t, machineAt(t, m, "nas.lan", m.Password))
		if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, found.Code, passphrase, 7); err != nil {
			t.Fatal(err)
		}
		tried, _ := m.Logins()
		m.HostKey = offsitetest.NewHostKey()
		b := realBackup(-1, auto)
		f.has(1, b)
		f.copying(t)
		pass(4 * time.Hour)
		if now, _ := m.Logins(); now != tried || len(m.Files()) != 0 {
			t.Errorf("another machine got %d logins and %d files", now-tried, len(m.Files()))
		}
		wantAlerts(t, in, "another machine", "ntfy.sh: "+alert.Message{Event: alert.CopyFailed, Server: "demo"}.Text())
		if o, err := f.svc.Offsite(t.Context(), CLI); err != nil || !strings.Contains(o.Last.Problem, fingerprint(m)) || o.Fingerprint == fingerprint(m) {
			t.Errorf("Offsite = %+v, %v; want the old fingerprint, and the new one in the problem", o, err)
		}

		found = f.find(t, machineAt(t, m, "nas.lan", m.Password))
		if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, found.Code, "", 7); err != nil {
			t.Fatal(err)
		}
		pass(time.Minute)
		if _, ok := m.Files()[f.install(t)+"/"+copyOfBackup(1, "demo", b)]; !ok {
			t.Errorf("once it is confirmed it has %d files, not the copy", len(m.Files()))
		}
		wantAlerts(t, in, "confirmed", "ntfy.sh: "+alert.Message{Event: alert.CopyWorks, Server: "demo"}.Text())
	})
}

// A folder of the same name is another one in someone else's home folder. A
// new password, or a new key of the machine, changes nothing about its copies.
func TestSetOffsite_AnotherUser(t *testing.T) {
	f := newAccessFixture(t)
	m := withMachine(f)
	set := func() {
		t.Helper()
		found := f.find(t, machineAt(t, m, "nas.lan", m.Password))
		if err := f.svc.ConfirmOffsiteMachine(t.Context(), CLI, found.Code, passphrase, 7); err != nil {
			t.Fatal(err)
		}
	}
	set()
	mustExec(t, f, seedCopies)
	before := f.copyRows(t)
	m.Password, m.HostKey = "an0ther one", offsitetest.NewHostKey()
	if set(); f.copyRows(t) != before {
		t.Errorf("with a new password the copies are %q, want %q", f.copyRows(t), before)
	}
	m.User = "someone"
	if set(); f.copyRows(t) != "" {
		t.Errorf("of another user the copies are %q, want none", f.copyRows(t))
	}
}

func TestSetOffsite_WebDAV(t *testing.T) {
	f := newFixture(t)
	cloud := offsitetest.NewNextcloud()
	f.svc.offsite.client = offsite.Client{Transport: http.RoundTripper(cloud), WorkFactor: cheap}
	target, err := offsite.ParseWebDAV(cloud.Address, cloud.User, cloud.Password)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetOffsite(t.Context(), CLI, target, passphrase, 3); err != nil {
		t.Fatal(err)
	}
	want := OffsiteTarget{Kind: offsite.WebDAV, Address: cloud.Address, Username: cloud.User, Keep: 3}
	if got, err := f.svc.Offsite(t.Context(), CLI); err != nil || got != want {
		t.Errorf("Offsite = %+v, %v; want %+v", got, err, want)
	}
	for err, want := range map[error]string{
		offsite.ErrWebDAV: offsite.ErrWebDAV.Error(), offsite.ErrLogin: offsite.ErrLogin.Error(),
		offsite.ErrHost: offsite.ErrHost.Error(), offsite.ErrFolder: offsite.ErrFolder.Error(),
	} {
		if got, ok := Refusal(err); !ok || got != want {
			t.Errorf("Refusal(%v) = %q, %t", err, got, ok)
		}
	}
}
