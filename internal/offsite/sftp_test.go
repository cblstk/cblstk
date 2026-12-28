package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"io/fs"
	"net"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

// sftpTarget is machine as an admin would set it up, with its password.
func sftpTarget(machine *offsitetest.SFTP) Target {
	return Target{
		Kind: SFTP, Address: "nas.lan:22", Folder: machine.Folder, Username: machine.User, Secret: machine.Password, HostKey: hostKeyOf(machine),
	}
}

func hostKeyOf(machine *offsitetest.SFTP) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(machine.HostKey.PublicKey())))
}

func openSFTP(t *testing.T, machine *offsitetest.SFTP, target Target) *Storage {
	t.Helper()
	s, err := Client{Dial: machine.Dial, WorkFactor: cheap, PartSize: testPart}.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLogInWithAKey(t *testing.T) {
	machine := offsitetest.NewSFTP()
	secret, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	target := sftpTarget(machine)
	target.Secret = secret
	line, err := PublicLine(secret)
	if err != nil || !strings.HasPrefix(line, "ssh-ed25519 ") || !strings.HasSuffix(line, " cblstk") || strings.Contains(line, "\n") {
		t.Fatalf("PublicLine = %q, %v", line, err)
	}
	machine.Password = ""
	if err := openSFTP(t, machine, target).Check(t.Context(), "a1/test", passphrase); err == nil {
		t.Error("a key logs in that the machine doesn't know")
	}
	machine.Key = line
	if err := openSFTP(t, machine, target).Check(t.Context(), "a1/test", passphrase); err != nil {
		t.Errorf("Check = %v", err)
	}
	if other, err := NewKey(); err != nil || other == secret {
		t.Errorf("another key is the same, %v", err)
	}
	if _, err := PublicLine(machine.Password); err == nil {
		t.Error("a password has a public line")
	}
}

// The password goes only where it isn't shown.
func TestLogInByDialog(t *testing.T) {
	machine := offsitetest.NewSFTP()
	machine.Dialog = true
	if err := openSFTP(t, machine, sftpTarget(machine)).Check(t.Context(), "a1/test", passphrase); err != nil {
		t.Errorf("Check = %v", err)
	}
}

// An older machine has only an RSA key, and shows no signature with SHA-1.
func TestRSAHostKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	machine := offsitetest.NewSFTP()
	if machine.HostKey, err = ssh.NewSignerFromKey(key); err != nil {
		t.Fatal(err)
	}
	target := sftpTarget(machine)
	if got, err := (Client{Dial: machine.Dial}).HostKey(t.Context(), target); err != nil || got != target.HostKey {
		t.Errorf("HostKey = %q, %v", got, err)
	}
	if err := openSFTP(t, machine, target).Check(t.Context(), "a1/test", passphrase); err != nil {
		t.Errorf("Check = %v", err)
	}
}

// Before an admin has confirmed whose machine it is, nothing is sent to it.
func TestHostKey(t *testing.T) {
	machine := offsitetest.NewSFTP()
	target := sftpTarget(machine)
	target.HostKey = ""
	if _, err := (Client{Dial: machine.Dial}).Open(target); err == nil {
		t.Error("storage opens without the machine's key")
	}
	key, err := Client{Dial: machine.Dial}.HostKey(t.Context(), target)
	if err != nil || key != hostKeyOf(machine) {
		t.Errorf("HostKey = %q, %v; want %q", key, err, hostKeyOf(machine))
	}
	if got, err := Fingerprint(key); err != nil || got != ssh.FingerprintSHA256(machine.HostKey.PublicKey()) {
		t.Errorf("Fingerprint = %q, %v", got, err)
	}
	if got, err := Fingerprint("no key"); err == nil {
		t.Errorf("Fingerprint of nothing = %q", got)
	}
	if tried, _ := machine.Logins(); tried != 0 {
		t.Error("asking for the key sends the password")
	}
}

func TestHostKeyOfNobody(t *testing.T) {
	refused := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("connection refused") }
	if key, err := (Client{Dial: refused}).HostKey(t.Context(), sftpTarget(offsitetest.NewSFTP())); err == nil || key != "" {
		t.Errorf("HostKey = %q, %v", key, err)
	}
}

func TestAnotherMachine(t *testing.T) {
	machine := offsitetest.NewSFTP()
	s := openSFTP(t, machine, sftpTarget(machine))
	put(t, s, "copy", []byte("x"))
	tried, _ := machine.Logins()
	machine.HostKey = offsitetest.NewHostKey()
	err := s.Put(t.Context(), "copy", strings.NewReader("y"), 1, passphrase)
	if !errors.Is(err, ErrHostKey) || !strings.Contains(err.Error(), ssh.FingerprintSHA256(machine.HostKey.PublicKey())) {
		t.Errorf("Put = %v", err)
	}
	if now, _ := machine.Logins(); now != tried {
		t.Error("another machine gets the password")
	}
}

func TestSFTPWrongSettings(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*Target)
		want   string // in the error
	}{
		"user":     {func(t *Target) { t.Username = "other" }, "refuses the user or password"},
		"password": {func(t *Target) { t.Secret = "wr0ng" }, "refuses the user or password"},
		"folder":   {func(t *Target) { t.Folder = "/mnt/usb" }, "no folder /mnt/usb"},
	} {
		machine := offsitetest.NewSFTP()
		target := sftpTarget(machine)
		tt.change(&target)
		s := openSFTP(t, machine, target)
		dials := time.Now()
		err := s.Check(t.Context(), "a1/test", passphrase)
		if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), target.Secret) {
			t.Errorf("another %s: Check = %v, want %q", name, err, tt.want)
		}
		if time.Since(dials) > retryWait {
			t.Errorf("another %s: it tries again", name)
		}
	}
}

// Where a disk isn't mounted there are no copies to be seen, but they aren't
// gone, and none may end up beside it.
func TestFolderThatIsGone(t *testing.T) {
	machine := offsitetest.NewSFTP()
	s := openSFTP(t, machine, sftpTarget(machine))
	put(t, s, "a1/7/x", []byte("x"))
	machine.RemoveFolder()
	_, listed := s.List(t.Context(), "a1/")
	_, got := s.Get(t.Context(), "a1/7/x", passphrase)
	for what, err := range map[string]error{
		"Put": s.Put(t.Context(), "a1/7/x", strings.NewReader("x"), 1, passphrase), "List": listed, "Get": got,
		"Delete": s.Delete(t.Context(), "a1/7/x"), "Clean": s.Clean(t.Context(), "a1/"),
	} {
		if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "no folder backups") {
			t.Errorf("%s = %v", what, err)
		}
	}
	if left := machine.Files(); len(left) != 0 {
		t.Errorf("%d files are there", len(left))
	}
}

func TestWholeFolderPath(t *testing.T) {
	machine := offsitetest.NewSFTP()
	target := sftpTarget(machine)
	target.Folder = "/home/backup/backups"
	put(t, openSFTP(t, machine, target), "a1/7/x", []byte("x"))
	if len(machine.Files()) != 1 {
		t.Error("it isn't there")
	}
}

// when makes machine answer the requests that match in another way, the first
// times of them, and returns when each of them came.
func when(machine *offsitetest.SFTP, match func(offsitetest.SFTPRequest) bool, times int, instead func(offsitetest.SFTPRequest) error) func() []time.Duration {
	start := time.Now()
	came := make(chan time.Duration, 1000)
	left := make(chan struct{}, times)
	for range times {
		left <- struct{}{}
	}
	machine.Before = func(r offsitetest.SFTPRequest) error {
		if !match(r) {
			return nil
		}
		came <- time.Since(start)
		select {
		case <-left:
			return instead(r)
		default:
			return nil
		}
	}
	return func() []time.Duration {
		var all []time.Duration
		for range len(came) {
			all = append(all, <-came)
		}
		return all
	}
}

func hangsUp(r offsitetest.SFTPRequest) error {
	r.HangUp()
	return errors.New("gone")
}

func saysNothing(r offsitetest.SFTPRequest) error {
	<-r.Gone
	return errors.New("gone")
}

func answers(err error) func(offsitetest.SFTPRequest) error {
	return func(offsitetest.SFTPRequest) error { return err }
}

// A file goes on where it was when the connection broke, and what the other
// machine refuses isn't tried again.
func TestSFTPPutTriesAgain(t *testing.T) {
	t.Parallel()
	const always = 100
	secondPart := func(r offsitetest.SFTPRequest) bool { return r.Method == "WriteAt" && r.Offset == testPart }
	method := func(name string) func(offsitetest.SFTPRequest) bool {
		return func(r offsitetest.SFTPRequest) bool {
			return r.Method == name && !strings.HasSuffix(r.Path, "/backups") && r.Path != "backups"
		}
	}
	tests := []struct {
		name     string
		match    func(offsitetest.SFTPRequest) bool
		times    int
		instead  func(offsitetest.SFTPRequest) error
		wantCame []time.Duration
		wantErr  string // in the error; "" for none
	}{
		{name: "the connection breaks", match: secondPart, times: 2, instead: hangsUp, wantCame: []time.Duration{0, retryWait, 2 * retryWait}},
		{name: "it always breaks", match: secondPart, times: always, instead: hangsUp, wantCame: []time.Duration{0, retryWait, 2 * retryWait}, wantErr: "connection lost"},
		{name: "it hangs once", match: secondPart, times: 1, instead: saysNothing, wantCame: []time.Duration{0, idle + retryWait}},
		{name: "it hangs", match: secondPart, times: always, instead: saysNothing,
			wantCame: []time.Duration{0, idle + retryWait, 2 * (idle + retryWait)}, wantErr: "the storage did nothing for 2m0s"},
		{name: "no space left", match: secondPart, times: always, instead: answers(sftp.ErrSSHFxFailure), wantCame: []time.Duration{0}, wantErr: "is its disk full?"},
		{name: "it can't write", match: method("Put"), times: always, instead: answers(sftp.ErrSSHFxPermissionDenied), wantCame: []time.Duration{0}, wantErr: "permission denied"},
		{name: "no renaming over a file", match: method("PosixRename"), times: always, instead: answers(sftp.ErrSSHFxOpUnsupported), wantCame: []time.Duration{0}},
		{name: "no renaming at all", match: method("PosixRename"), times: always, instead: answers(sftp.ErrSSHFxPermissionDenied), wantCame: []time.Duration{0}, wantErr: "permission denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				machine := offsitetest.NewSFTP()
				s, content := openSFTP(t, machine, sftpTarget(machine)), noise(testPart+1000)
				put(t, s, "copy", []byte("old"))
				came := when(machine, tt.match, tt.times, tt.instead)
				err := s.Put(t.Context(), "copy", bytes.NewReader(content), int64(len(content)), passphrase)
				if got := errText(err); (got == "") != (tt.wantErr == "") || !strings.Contains(got, tt.wantErr) {
					t.Errorf("Put = %q, want %q", got, tt.wantErr)
				}
				if got := came(); !reflect.DeepEqual(got, tt.wantCame) {
					t.Errorf("requests after %v, want %v", got, tt.wantCame)
				}
				if left := machine.Uploads(); left != nil {
					t.Errorf("uploads are left: %v", left)
				}
				want := []byte("old")
				if tt.wantErr == "" {
					want = content
				}
				if got, err := read(s, "copy", passphrase); err != nil || !bytes.Equal(got, want) {
					t.Errorf("afterwards the copy has %d bytes, %v; want %d", len(got), err, len(want))
				}
			})
		})
	}
}

func TestSFTPGetThatStops(t *testing.T) {
	for name, tt := range map[string]struct {
		instead func(offsitetest.SFTPRequest) error
		want    error
	}{
		"hangs":  {saysNothing, idleError(idle)},
		"breaks": {hangsUp, sftp.ErrSSHFxConnectionLost},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				machine := offsitetest.NewSFTP()
				s, content := openSFTP(t, machine, sftpTarget(machine)), noise(10<<20)
				put(t, s, "copy", content)
				when(machine, func(r offsitetest.SFTPRequest) bool { return r.Method == "ReadAt" && r.Offset >= 6<<20 }, 1000, tt.instead)
				got, err := read(s, "copy", passphrase)
				if !errors.Is(err, tt.want) || errors.Is(err, io.EOF) || len(got) == 0 || !bytes.HasPrefix(content, got) {
					t.Errorf("read %d bytes, %v; want %v", len(got), err, tt.want)
				}
			})
		})
	}
}

func TestSFTPEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		machine := offsitetest.NewSFTP()
		s := openSFTP(t, machine, sftpTarget(machine))
		when(machine, func(r offsitetest.SFTPRequest) bool { return r.Method == "WriteAt" }, 1000, saysNothing)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := s.Put(ctx, "copy", strings.NewReader("x"), 1, passphrase); !errors.Is(err, context.DeadlineExceeded) || machine.Uploads() != nil {
			t.Errorf("Put = %v, and leaves the uploads %v", err, machine.Uploads())
		}
	})
}

func TestSFTPClean(t *testing.T) {
	machine := offsitetest.NewSFTP()
	s := openSFTP(t, machine, sftpTarget(machine))
	put(t, s, "a1/7/whole", []byte("x"))
	for _, name := range []string{"a1/7/x.part", "a1/7/y.part", "a1/8/x.part", "b2/7/x.part"} {
		machine.Put(name, []byte("half"))
	}
	if files, err := s.List(t.Context(), "a1/"); err != nil || len(files) != 1 {
		t.Errorf("List = %v, %v", files, err)
	}
	if err := s.Clean(t.Context(), "a1/"); err != nil {
		t.Errorf("Clean = %v", err)
	}
	if left := machine.Uploads(); !reflect.DeepEqual(left, []string{"b2/7/x"}) || len(machine.Files()) != 1 {
		t.Errorf("left are %v and %d files", left, len(machine.Files()))
	}
}

// Neither can it with folders in folders: names don't get longer and longer.
func TestWalkEnds(t *testing.T) {
	asked := 0
	files, err := walk("a1/", func(string) ([]entry, error) {
		asked++
		return []entry{{name: "x"}, {name: strings.Repeat("y", 99), folder: true}}, nil
	})
	if err != nil || asked != 11 || len(files) != 11 {
		t.Errorf("walk = %d files of %d folders, %v", len(files), asked, err)
	}
	files, err = walk("a1/", func(string) ([]entry, error) {
		return []entry{{name: "x", folder: true}, {name: "y", folder: true}}, nil
	})
	if !errors.Is(err, errTooMany) || files != nil {
		t.Errorf("walk = %d files, %v", len(files), err)
	}
}

// The storage can't fill the memory with a list, and is asked for it only once.
func TestSFTPListWithoutEnd(t *testing.T) {
	machine := offsitetest.NewSFTP()
	machine.Endless = true
	s := openSFTP(t, machine, sftpTarget(machine))
	if files, err := s.List(t.Context(), "a1/"); !errors.Is(err, errTooMany) || files != nil {
		t.Errorf("List = %d files, %v", len(files), err)
	}
	if err := s.Clean(t.Context(), "a1/"); !errors.Is(err, errTooMany) {
		t.Errorf("Clean = %v", err)
	}
	if _, logins := machine.Logins(); logins != 2 {
		t.Errorf("it logs in %d times", logins)
	}
}

func TestSFTPCheck(t *testing.T) {
	for name, tt := range map[string]struct {
		method, want string
		wantLeft     int
	}{
		"it can't make folders": {"Mkdir", "store a test file: ", 0},
		"it can't read":         {"Get", "read the test file: ", 0},
		"it can't list":         {"List", "list the test file: ", 0},
		"it can't delete":       {"Remove", "delete the test file: ", 1},
	} {
		machine := offsitetest.NewSFTP()
		s := openSFTP(t, machine, sftpTarget(machine))
		when(machine, func(r offsitetest.SFTPRequest) bool { return r.Method == tt.method }, 1000, answers(sftp.ErrSSHFxPermissionDenied))
		if err := s.Check(t.Context(), "a1/test", passphrase); !errors.Is(err, fs.ErrPermission) || !strings.HasPrefix(err.Error(), tt.want) {
			t.Errorf("%s: Check = %v, want %q", name, err, tt.want)
		}
		if left := machine.Files(); len(left) != tt.wantLeft {
			t.Errorf("%s: %d files are left", name, len(left))
		}
	}
}
