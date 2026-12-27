package panel

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

const (
	passphrase = "correct horse battery"
	cheap      = 10 // as in internal/offsite's tests
)

// elsewhere is every storage that a fixture can reach, by host.
type elsewhere map[string]*bucket

// bucket is a storage whose behavior can change while it is used.
type bucket struct {
	*offsitetest.S3
	mu     sync.Mutex
	before func(http.ResponseWriter, *http.Request) bool // as offsitetest.S3 has it
}

func newBucket() *bucket {
	b := &bucket{S3: offsitetest.NewS3()}
	b.Before = func(w http.ResponseWriter, r *http.Request) bool {
		b.mu.Lock()
		before := b.before
		b.mu.Unlock()
		return before != nil && before(w, r)
	}
	return b
}

// on has b ask before first from now on; nil for nothing.
func (b *bucket) on(before func(http.ResponseWriter, *http.Request) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.before = before
}

func (e elsewhere) RoundTrip(r *http.Request) (*http.Response, error) {
	if e[r.URL.Host] == nil {
		return nil, errors.New("no such host")
	}
	return e[r.URL.Host].RoundTrip(r)
}

// withStorage gives f an empty bucket at each host.
func withStorage(f *fixture, hosts ...string) elsewhere {
	e := elsewhere{}
	for _, host := range hosts {
		e[host] = newBucket()
	}
	f.svc.offsite.client = offsite.Client{Transport: e, WorkFactor: cheap}
	return e
}

// bucketAt is the target for the bucket at host.
func bucketAt(t *testing.T, host string) offsite.Target {
	t.Helper()
	b := offsitetest.NewS3()
	target, err := offsite.ParseS3("https://"+host, b.Region, b.Bucket, b.Key, b.Secret)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

// copyTo has f's backups copied to the bucket at host.
func (f *fixture) copyTo(t *testing.T, host string, keep int) {
	t.Helper()
	if err := f.svc.SetOffsite(t.Context(), CLI, bucketAt(t, host), passphrase, keep); err != nil {
		t.Fatal(err)
	}
}

// install is the folder that f's copies are in.
func (f *fixture) install(t *testing.T) string {
	t.Helper()
	return f.query(t, `SELECT install FROM offsite_target`)
}

// stored returns the names of the files in b, sorted, without the folder of f.
func (f *fixture) stored(t *testing.T, b *bucket) []string {
	t.Helper()
	var names []string
	for _, name := range slices.Sorted(maps.Keys(b.Files())) {
		names = append(names, strings.TrimPrefix(name, f.install(t)+"/"))
	}
	return names
}

const seedCopies = `INSERT INTO offsite_copies (server_id, name, size, copied_at, deleted) VALUES
	(1, '20261209T090000Z-auto.demo.tar.gz.age', 5, 'c', 0), (1, '20261209T080000Z-auto.demo.tar.gz.age', 5, 'c', 1)`

func (f *fixture) copyRows(t *testing.T) string {
	t.Helper()
	return f.query(t, `SELECT coalesce(group_concat(server_id || ' ' || name || ' ' || size || ' ' || deleted, ', ' ORDER BY server_id, name), '') FROM offsite_copies`)
}

func TestSetOffsite(t *testing.T) {
	f := newAccessFixture(t)
	e := withStorage(f, "a.example", "b.example")
	admin := accessActors["admin"]
	if _, err := f.svc.Offsite(t.Context(), admin); !errors.Is(err, ErrNoOffsite) {
		t.Errorf("Offsite before there is one = %v, want ErrNoOffsite", err)
	}
	if err := f.svc.SetOffsite(t.Context(), admin, bucketAt(t, "a.example"), passphrase, 7); err != nil {
		t.Fatal(err)
	}
	want := OffsiteTarget{Kind: offsite.S3, Address: "https://a.example", Region: "garage", Folder: "backups", Username: e["a.example"].Key, Keep: 7}
	if got, err := f.svc.Offsite(t.Context(), admin); err != nil || got != want {
		t.Errorf("Offsite = %+v, %v; want %+v", got, err, want)
	}
	install := f.install(t)
	if !regexp.MustCompile(`^cblstk-[a-z0-9]{26}$`).MatchString(install) {
		t.Errorf("the copies' folder is %q", install)
	}
	if got := e["a.example"].Files(); len(got) != 0 {
		t.Errorf("the test left %d files", len(got))
	}
	mustExec(t, f, seedCopies)
	before := f.copyRows(t)

	t.Run("the same storage again", func(t *testing.T) {
		if err := f.svc.SetOffsite(t.Context(), admin, bucketAt(t, "a.example"), "", 9); err != nil {
			t.Fatal(err)
		}
		if got := f.query(t, `SELECT install || passphrase || keep FROM offsite_target`); got != install+passphrase+"9" || f.copyRows(t) != before {
			t.Errorf("stored %q and the copies %q, want what was there and to keep 9", got, f.copyRows(t))
		}
	})
	t.Run("another storage and back", func(t *testing.T) {
		if err := f.svc.SetOffsite(t.Context(), admin, bucketAt(t, "b.example"), "another passphrase", 9); err != nil {
			t.Fatal(err)
		}
		if got := f.copyRows(t); got != "" || f.install(t) != install {
			t.Errorf("at a new storage the copies are %q, want none", got)
		}
		// What is there in the end: a copy of each server's, one of a server
		// that is gone, and files that aren't copies.
		for _, name := range []string{
			"1/20261209T090000Z-auto.demo.tar.gz.age", "2/20261209T070000Z-manual.old-name.tar.gz.age",
			"8/20261209T070000Z-manual.gone.tar.gz.age", "1/notes.txt", "x/20261209T090000Z-auto.demo.tar.gz.age",
		} {
			e["a.example"].Put(install+"/"+name, []byte("12345"))
		}
		if err := f.svc.SetOffsite(t.Context(), admin, bucketAt(t, "a.example"), "", 9); err != nil {
			t.Fatal(err)
		}
		want := "1 20261209T090000Z-auto.demo.tar.gz.age 5 0, 2 20261209T070000Z-manual.old-name.tar.gz.age 5 0"
		if got := f.copyRows(t); got != want {
			t.Errorf("back at the first storage the copies are\n%q\nwant\n%q", got, want)
		}
	})
	t.Run("another passphrase", func(t *testing.T) {
		if err := f.svc.ChangeOffsite(t.Context(), admin, "yet another one", 3); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.ChangeOffsite(t.Context(), admin, "", 4); err != nil {
			t.Fatal(err)
		}
		if got := f.query(t, `SELECT address || ' ' || passphrase || ' ' || keep FROM offsite_target`); got != "https://a.example yet another one 4" || f.copyRows(t) == "" {
			t.Errorf("stored %q and the copies %q", got, f.copyRows(t))
		}
	})
	t.Run("none", func(t *testing.T) {
		if err := f.svc.RemoveOffsite(t.Context(), admin); err != nil {
			t.Fatal(err)
		}
		if got := f.query(t, `SELECT count(*) FROM offsite_target`) + f.copyRows(t); got != "0" {
			t.Errorf("left %q", got)
		}
		if len(e["a.example"].Files()) != 5 {
			t.Error("the copies are gone too")
		}
		for what, err := range map[string]error{
			"remove": f.svc.RemoveOffsite(t.Context(), admin), "change": f.svc.ChangeOffsite(t.Context(), admin, passphrase, 3),
		} {
			if !errors.Is(err, ErrNoOffsite) {
				t.Errorf("%s = %v, want ErrNoOffsite", what, err)
			}
		}
	})
	const a, b = "s3 backups at a.example", "s3 backups at b.example"
	wantAudit := "offsite_set " + a + ", keep 7|offsite_set " + a + ", keep 9|offsite_set " + b + ", keep 9|offsite_set " + a + ", keep 9|offsite_set " +
		a + ", keep 3|offsite_set " + a + ", keep 4|offsite_remove " + a
	if got := f.query(t, `SELECT group_concat(action || ' ' || detail, '|' ORDER BY id) FROM audit_log WHERE user_id = 1`); got != wantAudit {
		t.Errorf("audit rows =\n%q\nwant\n%q", got, wantAudit)
	}
}

// What isn't right, or doesn't work, changes nothing.
func TestSetOffsite_Refused(t *testing.T) {
	wrongSecret := bucketAt(t, "a.example")
	wrongSecret.Secret = "s3cret"
	long := strings.Repeat("ä", MaxPassphrase)
	tests := []struct {
		name       string
		target     offsite.Target
		passphrase string
		keep       int
		want       string
	}{
		{name: "no passphrase", target: bucketAt(t, "a.example"), keep: 7, want: "the passphrase must have 12 to 256 characters"},
		{name: "a short passphrase", target: bucketAt(t, "a.example"), passphrase: strings.Repeat("ä", 11), keep: 7, want: "the passphrase must have 12 to 256 characters"},
		{name: "a long passphrase", target: bucketAt(t, "a.example"), passphrase: long + "x", keep: 7, want: "the passphrase must have 12 to 256 characters"},
		{name: "a broken passphrase", target: bucketAt(t, "a.example"), passphrase: passphrase + "\xff", keep: 7, want: "the passphrase must have 12 to 256 characters"},
		{name: "keep none", target: bucketAt(t, "a.example"), passphrase: long, keep: 0, want: "the number of copies to keep must be from 1 to 1000"},
		{name: "keep too many", target: bucketAt(t, "a.example"), passphrase: long, keep: 1001, want: "the number of copies to keep must be from 1 to 1000"},
		{name: "a wrong secret", target: wrongSecret, passphrase: long, keep: 1000, want: "the off-site storage can't be used: store a test file: 403 SignatureDoesNotMatch: The request signature we calculated does not match the signature you provided."},
		{name: "no answer", target: bucketAt(t, "hangs.example"), passphrase: long, keep: 1, want: "the off-site storage can't be used: no answer in a minute"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				e := withStorage(f, "a.example", "hangs.example")
				e["hangs.example"].on(func(_ http.ResponseWriter, r *http.Request) bool { <-r.Context().Done(); return true })
				err := f.svc.SetOffsite(t.Context(), CLI, tt.target, tt.passphrase, tt.keep)
				if got, ok := Refusal(err); !ok || got != tt.want {
					t.Errorf("SetOffsite = %v, and says %q, want %q", err, got, tt.want)
				}
				if got := f.query(t, `SELECT (SELECT count(*) FROM offsite_target) + (SELECT count(*) FROM audit_log)`); got != "0" {
					t.Errorf("%s rows were stored", got)
				}
			})
		})
	}
}

func TestOffsiteIsForAdmins(t *testing.T) {
	f := newAccessFixture(t)
	e := withStorage(f, "a.example")
	f.copyTo(t, "a.example", 7)
	asked := false
	e["a.example"].on(func(http.ResponseWriter, *http.Request) bool { asked = true; return false })
	for _, name := range []string{"viewer", "operator", "owner"} {
		by := accessActors[name]
		_, err := f.svc.Offsite(t.Context(), by)
		for what, err := range map[string]error{
			"see":    err,
			"set":    f.svc.SetOffsite(t.Context(), by, bucketAt(t, "a.example"), passphrase, 3),
			"change": f.svc.ChangeOffsite(t.Context(), by, passphrase, 3),
			"remove": f.svc.RemoveOffsite(t.Context(), by),
		} {
			if !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: %s = %v, want ErrForbidden", name, what, err)
			}
		}
	}
	if got := f.query(t, `SELECT keep FROM offsite_target`); got != "7" || asked {
		t.Errorf("keep = %s, and the storage was asked: %t", got, asked)
	}
}

func TestSwitchCopying(t *testing.T) {
	f := newAccessFixture(t)
	owner := accessActors["owner"]
	for _, on := range []bool{false, true} {
		if err := f.svc.SwitchCopying(t.Context(), owner, 1, on); err != nil {
			t.Fatal(err)
		}
		if srv, err := f.svc.Server(t.Context(), owner, 1); err != nil || srv.Offsite != on {
			t.Errorf("Server = %+v, %v; want Offsite %t", srv, err, on)
		}
	}
	if got := f.query(t, `SELECT group_concat(user_id || server_id || action || detail, ' ' ORDER BY id) FROM audit_log`); got != "21server_offsiteoff 21server_offsiteon" {
		t.Errorf("audit rows = %q", got)
	}
}

func mustExec(t *testing.T, f *fixture, query string) {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// down is a storage that is out of order.
func down(w http.ResponseWriter, _ *http.Request) bool {
	offsitetest.Refuse(w, http.StatusServiceUnavailable, "SlowDown", "s0mewhere is out of order")
	return true
}

// decrypted is the content of the file name in b.
func decrypted(t *testing.T, e elsewhere, host, name, passphrase string) string {
	t.Helper()
	s, err := offsite.Client{Transport: e, WorkFactor: cheap}.Open(bucketAt(t, host))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Get(t.Context(), name, passphrase)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	defer func() { _ = r.Close() }()
	content, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(content)
}

// recorder answers nothing and remembers the files that are sent, in order.
func recorder(sent *[]string) func(http.ResponseWriter, *http.Request) bool {
	return func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut {
			*sent = append(*sent, r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:])
		}
		return false
	}
}
