package offsite

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

func openWebDAV(t *testing.T, server *offsitetest.WebDAV) *Storage {
	t.Helper()
	target, err := ParseWebDAV(server.Address, server.User, server.Password)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Client{Transport: server, WorkFactor: cheap, PartSize: testPart}.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func eachWebDAV(t *testing.T, test func(t *testing.T, server *offsitetest.WebDAV)) {
	for name, server := range map[string]func() *offsitetest.WebDAV{"WebDAV": offsitetest.NewWebDAV, "Nextcloud": offsitetest.NewNextcloud} {
		t.Run(name, func(t *testing.T) { test(t, server()) })
	}
}

// beforeDAV is before, for a WebDAV server.
func beforeDAV(server *offsitetest.WebDAV, match func(*http.Request) bool, times int, instead http.HandlerFunc) *[]time.Duration {
	bucket := new(offsitetest.S3)
	came := before(bucket, match, times, instead)
	server.Before = bucket.Before
	return came
}

func refuseDAV(status int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { offsitetest.RefuseDAV(w, status, message) }
}

func is(method string) func(*http.Request) bool {
	return func(r *http.Request) bool { return r.Method == method }
}

func TestWebDAVWrongPassword(t *testing.T) {
	eachWebDAV(t, func(t *testing.T, server *offsitetest.WebDAV) {
		s := openWebDAV(t, server)
		server.Password = "another"
		came := beforeDAV(server, func(*http.Request) bool { return true }, 0, nil)
		if _, err := s.Get(t.Context(), "a1/x", passphrase); errText(err) != "401 Unauthorized: Cannot authenticate over ajax calls" || len(*came) != 1 {
			t.Errorf("Get = %v after %d requests", err, len(*came))
		}
		if err := s.Check(t.Context(), "a1/x", passphrase); err == nil {
			t.Error("Check = nil")
		}
	})
}

func TestWebDAVFolderThatIsGone(t *testing.T) {
	eachWebDAV(t, func(t *testing.T, server *offsitetest.WebDAV) {
		s := openWebDAV(t, server)
		put(t, s, "a1/7/x", []byte("x"))
		server.RemoveFolder()
		_, listed := s.List(t.Context(), "a1/")
		_, got := s.Get(t.Context(), "a1/7/x", passphrase)
		for what, err := range map[string]error{
			"Put": s.Put(t.Context(), "a1/7/x", strings.NewReader("x"), 1, passphrase), "List": listed, "Get": got, "Delete": s.Delete(t.Context(), "a1/7/x"),
			"Put beside": s.Put(t.Context(), "x", strings.NewReader("x"), 1, passphrase),
		} {
			if err == nil || !strings.Contains(err.Error(), "has no folder "+server.Address) {
				t.Errorf("%s = %v", what, err)
			}
		}
	})
}

// What is sent once more and what isn't. A Nextcloud gets chunks, which can be
// sent again; for others a file is one request, which can't.
func TestWebDAVPutTriesAgain(t *testing.T) {
	const always = 100
	secondChunk := func(r *http.Request) bool {
		return r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/00002")
	}
	tests := []struct {
		name     string
		server   func() *offsitetest.WebDAV
		match    func(*http.Request) bool
		times    int
		instead  http.HandlerFunc
		wantCame []time.Duration
		wantErr  string // "" for none
	}{
		{name: "a chunk, busy", server: offsitetest.NewNextcloud, match: secondChunk, times: 2, instead: refuseDAV(503, "maintenance"),
			wantCame: []time.Duration{0, retryWait, 2 * retryWait}},
		{name: "a chunk, locked", server: offsitetest.NewNextcloud, match: secondChunk, times: 1, instead: refuseDAV(423, "is locked"),
			wantCame: []time.Duration{0, retryWait}},
		{name: "a chunk, hanging once", server: offsitetest.NewNextcloud, match: secondChunk, times: 1, instead: hangs,
			wantCame: []time.Duration{0, idle + retryWait}},
		{name: "a chunk, over the quota", server: offsitetest.NewNextcloud, match: secondChunk, times: always, instead: refuseDAV(507, "Insufficient space"),
			wantCame: []time.Duration{0, retryWait, 2 * retryWait}, wantErr: "507 Insufficient Storage: Insufficient space"},
		{name: "a chunk, refused", server: offsitetest.NewNextcloud, match: secondChunk, times: always, instead: refuseDAV(403, "no"),
			wantCame: []time.Duration{0}, wantErr: "403 Forbidden: no"},
		{name: "the last step, refused", server: offsitetest.NewNextcloud, match: is("MOVE"), times: always, instead: refuseDAV(403, "no"),
			wantCame: []time.Duration{0}, wantErr: "403 Forbidden: no"},
		{name: "a file, refused", server: offsitetest.NewWebDAV, match: is(http.MethodPut), times: always, instead: refuseDAV(503, "maintenance"),
			wantCame: []time.Duration{0}, wantErr: "503 Service Unavailable: maintenance"},
		{name: "a name, busy", server: offsitetest.NewWebDAV, match: is("MOVE"), times: 1, instead: refuseDAV(503, "maintenance"),
			wantCame: []time.Duration{0, retryWait}},
		{name: "a folder, refused", server: offsitetest.NewWebDAV, match: is("MKCOL"), times: always, instead: refuseDAV(403, "no"),
			wantCame: []time.Duration{0}, wantErr: "403 Forbidden: no"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				server, content := tt.server(), noise(testPart+1000)
				s := openWebDAV(t, server)
				put(t, s, "a1/copy", []byte("old"))
				came := beforeDAV(server, tt.match, tt.times, tt.instead)
				err := s.Put(t.Context(), "a1/copy", bytes.NewReader(content), int64(len(content)), passphrase)
				if got := errText(err); got != tt.wantErr {
					t.Errorf("Put = %q, want %q", got, tt.wantErr)
				}
				if !reflect.DeepEqual(*came, tt.wantCame) {
					t.Errorf("requests after %v, want %v", *came, tt.wantCame)
				}
				if left := server.Uploads(); left != nil {
					t.Errorf("uploads are left: %v", left)
				}
				want := []byte("old")
				if tt.wantErr == "" {
					want = content
				}
				if got, err := read(s, "a1/copy", passphrase); err != nil || !bytes.Equal(got, want) {
					t.Errorf("afterwards the copy has %d bytes, %v; want %d", len(got), err, len(want))
				}
			})
		})
	}
}

// To put the chunks of a large file together can take longer than a proxy in
// front of Nextcloud waits.
func TestNextcloudTakesItsTime(t *testing.T) {
	tests := []struct {
		name    string
		takes   time.Duration // 0: it never ends
		instead http.HandlerFunc
		want    time.Duration
		wantErr string
	}{
		{name: "a proxy gives up", takes: 3 * time.Minute, instead: refuse(504, "", ""), want: 3 * time.Minute},
		{name: "Nextcloud answers late", takes: 8 * time.Minute, instead: hangs, want: 8 * time.Minute},
		{name: "it says nothing", instead: hangs, want: assembling, wantErr: "the storage did nothing for 10m0s"},
		{name: "it never ends", instead: refuse(504, "", ""), want: assembling, wantErr: "504 Gateway Timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, content := offsitetest.NewNextcloud(), noise(testPart+1000)
				s, start := openWebDAV(t, server), time.Now()
				beforeDAV(server, is("MOVE"), 100, func(w http.ResponseWriter, r *http.Request) {
					if tt.takes == 0 {
						tt.instead(w, r)
						return
					}
					there := r.Clone(t.Context())
					if tt.name == "Nextcloud answers late" {
						time.Sleep(tt.takes)
						server.Serve(w, there)
						return
					}
					go func() {
						time.Sleep(tt.takes)
						server.Serve(httptest.NewRecorder(), there)
					}()
					tt.instead(w, r)
				})
				err := s.Put(t.Context(), "copy", bytes.NewReader(content), int64(len(content)), passphrase)
				if got := errText(err); got != tt.wantErr {
					t.Errorf("Put = %q, want %q", got, tt.wantErr)
				}
				if took := time.Since(start); took < tt.want || took > tt.want+3*retryWait {
					t.Errorf("it took %v, want %v", took, tt.want)
				}
				if stored := len(server.Files()) == 1; stored != (tt.wantErr == "") {
					t.Errorf("there are %d files", len(server.Files()))
				}
			})
		})
	}
}

func TestWebDAVClean(t *testing.T) {
	server := offsitetest.NewWebDAV()
	s := openWebDAV(t, server)
	put(t, s, "a1/7/whole", []byte("x"))
	for _, name := range []string{"a1/7/x.part", "a1/8/x.part", "b2/7/x.part"} {
		server.Put(name, []byte("half"))
	}
	if files, err := s.List(t.Context(), "a1/"); err != nil || len(files) != 1 {
		t.Errorf("List = %v, %v", files, err)
	}
	if err := s.Clean(t.Context(), "a1/"); err != nil {
		t.Errorf("Clean = %v", err)
	}
	if left := server.Uploads(); !reflect.DeepEqual(left, []string{"b2/7/x"}) || len(server.Files()) != 1 {
		t.Errorf("left are %v and %d files", left, len(server.Files()))
	}
}

// A Nextcloud doesn't list its uploads, and deletes old ones itself.
func TestNextcloudClean(t *testing.T) {
	if err := openWebDAV(t, offsitetest.NewNextcloud()).Clean(t.Context(), "a1/"); err != nil {
		t.Errorf("Clean = %v", err)
	}
}

// A list can have whole addresses, and is not to be trusted with names.
func TestWebDAVListOfAnotherKind(t *testing.T) {
	server := offsitetest.NewWebDAV()
	s := openWebDAV(t, server)
	answer := `<multistatus xmlns="DAV:">`
	for _, href := range []string{
		server.Address + "/a1/", "/srv/back%20ups/a1/", server.Address + "/a1/good%2Bone", "/srv/back%20ups/a1/good%20two",
		"/srv/back%20ups/a1/..%2F..%2Fetc", "/srv/back%20ups/a1/deep/er", "/etc/passwd", "%zz", "",
	} {
		answer += fmt.Sprintf(`<response><href>%s</href><propstat><prop><getcontentlength>7</getcontentlength><resourcetype/></prop></propstat></response>`, href)
	}
	beforeDAV(server, is("PROPFIND"), 1, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, answer+`</multistatus>`)
	})
	if got, err := s.List(t.Context(), "a1/"); err != nil || !reflect.DeepEqual(got, []File{{"a1/good+one", 7}, {"a1/good two", 7}}) {
		t.Errorf("List = %v, %v", got, err)
	}
	beforeDAV(server, is("PROPFIND"), 1, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>hello") })
	if got, err := s.List(t.Context(), "a1/"); err == nil {
		t.Errorf("List of a page = %v", got)
	}
}

func TestWebDAVCheck(t *testing.T) {
	for method, want := range map[string]string{
		http.MethodPut: "store a test file: ", http.MethodGet: "read the test file: ", "PROPFIND": "list the test file: ", http.MethodDelete: "delete the test file: ",
	} {
		eachWebDAV(t, func(t *testing.T, server *offsitetest.WebDAV) {
			beforeDAV(server, is(method), 100, refuseDAV(403, "no"))
			if err := openWebDAV(t, server).Check(t.Context(), "a1/test", passphrase); errText(err) != want+"403 Forbidden: no" {
				t.Errorf("without %s: Check = %v", method, err)
			}
		})
	}
	eachWebDAV(t, func(t *testing.T, server *offsitetest.WebDAV) {
		if err := openWebDAV(t, server).Check(t.Context(), "a1/test", passphrase); err != nil || len(server.Files()) != 0 {
			t.Errorf("Check = %v, and leaves %d files", err, len(server.Files()))
		}
	})
}
