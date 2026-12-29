package offsite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"filippo.io/age"

	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

const (
	passphrase = "correct horse battery"
	cheap      = 10      // 1 MiB, so that tests don't each take a second and 256 MiB
	testPart   = 5 << 20 // the least that S3 takes
)

// open returns the storage that bucket is, as an admin would set it up.
func open(t *testing.T, bucket *offsitetest.S3) *Storage {
	t.Helper()
	target, err := ParseS3("https://s3.example", bucket.Region, bucket.Bucket, bucket.Key, bucket.Secret)
	if err != nil {
		t.Fatal(err)
	}
	return openAt(t, bucket, target)
}

func openAt(t *testing.T, bucket *offsitetest.S3, target Target) *Storage {
	t.Helper()
	s, err := Client{Transport: bucket, WorkFactor: cheap, PartSize: testPart}.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// place is what a test sees of storage besides cblstk.
type place interface {
	Files() map[string][]byte
	Put(name string, content []byte)
	Uploads() []string // the names of what was begun and isn't whole
}

// eachKind runs test with an empty place of each kind, and what cblstk has of it.
func eachKind(t *testing.T, test func(t *testing.T, at place, s *Storage)) {
	t.Run("S3", func(t *testing.T) {
		t.Parallel()
		at := offsitetest.NewS3()
		test(t, at, open(t, at))
	})
	t.Run("SFTP", func(t *testing.T) {
		t.Parallel()
		at := offsitetest.NewSFTP()
		test(t, at, openSFTP(t, at, sftpTarget(at)))
	})
	for name, at := range map[string]*offsitetest.WebDAV{"WebDAV": offsitetest.NewWebDAV(), "Nextcloud": offsitetest.NewNextcloud()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, at, openWebDAV(t, at))
		})
	}
}

// noise returns size bytes, always the same. They are made once, since that is
// slow with the race detector, so nobody may change them.
func noise(size int) []byte { return allNoise()[:size:size] }

var allNoise = sync.OnceValue(func() []byte {
	b := make([]byte, 3*testPart)
	_, _ = rand.NewChaCha8([32]byte{}).Read(b)
	return b
})

func put(t *testing.T, s *Storage, name string, content []byte) {
	t.Helper()
	if err := s.Put(t.Context(), name, bytes.NewReader(content), int64(len(content)), passphrase); err != nil {
		t.Fatalf("Put = %v", err)
	}
}

func read(s *Storage, name, passphrase string) ([]byte, error) {
	f, err := s.Get(context.Background(), name, passphrase)
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(f)
	return content, errors.Join(err, f.Close())
}

// What age makes of a file is 200 bytes longer, and 16 for each 64 KiB.
func TestPutAndGet(t *testing.T) {
	t.Parallel()
	const chunk = 64 << 10
	onePart := testPart - 200 - 80*16 // as much as fits into one with 80 chunks
	for _, size := range []int{0, 1, chunk - 1, chunk, chunk + 1, onePart, onePart + 1, onePart + 2, 2*testPart + 12345} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			eachKind(t, func(t *testing.T, at place, s *Storage) {
				content := noise(size)
				put(t, s, "a1/7/x.tar.gz.age", content)
				got, err := read(s, "a1/7/x.tar.gz.age", passphrase)
				if err != nil || !bytes.Equal(got, content) {
					t.Fatalf("read back %d bytes, %v", len(got), err)
				}
				stored := at.Files()["a1/7/x.tar.gz.age"]
				if files, err := s.List(t.Context(), "a1/"); err != nil || !reflect.DeepEqual(files, []File{{Name: "a1/7/x.tar.gz.age", Size: int64(len(stored))}}) {
					t.Errorf("List = %v, %v", files, err)
				}
				if left := at.Uploads(); left != nil {
					t.Errorf("uploads are left: %v", left)
				}
			})
		})
	}
}

// S3 itself takes 10 000 parts, and R2 only equal ones.
func TestPartsAreFewEnough(t *testing.T) {
	for _, size := range []int64{1, partSize * maxParts, partSize*maxParts + 1, 1 << 40, 17 << 20 * maxParts, 5 << 40} {
		part := partSizeOf(size, partSize)
		if parts := (size + part - 1) / part; parts > maxParts || part < partSize || part > max(partSize, size/maxParts+1<<20) {
			t.Errorf("%d bytes are %d parts of %d", size, parts, part)
		}
	}
}

// Whoever runs the storage sees no content, and the age program opens a copy.
func TestCopyIsAnAgeFile(t *testing.T) {
	eachKind(t, func(t *testing.T, at place, s *Storage) {
		content := bytes.Repeat([]byte("readable "), 1000)
		put(t, s, "copy", content)
		stored := at.Files()["copy"]
		if bytes.Contains(stored, []byte("readable")) {
			t.Error("the storage can read it")
		}
		identity, err := age.NewScryptIdentity(passphrase)
		if err != nil {
			t.Fatal(err)
		}
		r, err := age.Decrypt(bytes.NewReader(stored), identity)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, content) {
			t.Errorf("age reads %d bytes, %v", len(got), err)
		}
	})
}

// A real copy costs what the age program's do, and has parts of 16 MiB.
func TestDefaults(t *testing.T) {
	if opened, err := (Client{}).Open(Target{Kind: S3}); err != nil || opened.workFactor != 18 || opened.at.(*s3).part != 16<<20 {
		t.Errorf("Open = %+v, %v", opened, err)
	}
}

func TestGetRefuses(t *testing.T) {
	eachKind(t, func(t *testing.T, at place, s *Storage) {
		content := noise(200_000)
		put(t, s, "good", content)
		good := at.Files()["good"]
		flipped := bytes.Clone(good)
		flipped[150_000] ^= 1
		at.Put("damaged", flipped)
		at.Put("cut short", good[:len(good)-1])
		at.Put("cut after a chunk", good[:200+16-16+64<<10+16])
		at.Put("costly", bytes.Replace(good, []byte(" 10\n"), []byte(" 19\n"), 1))
		at.Put("something else", []byte("hello"))
		at.Put("empty", nil)
		other := errors.New("any other error")
		for name, want := range map[string]error{
			"no such file": ErrNotFound, "damaged": other, "cut short": other, "cut after a chunk": other, "costly": other, "something else": other, "empty": other,
		} {
			got, err := read(s, name, passphrase)
			if err == nil || errors.Is(want, ErrNotFound) != errors.Is(err, ErrNotFound) || errors.Is(err, ErrPassphrase) || !bytes.HasPrefix(content, got) {
				t.Errorf("%s: read %d bytes, %v; want %v", name, len(got), err, want)
			}
		}
		if _, err := read(s, "good", passphrase+"!"); !errors.Is(err, ErrPassphrase) {
			t.Errorf("another passphrase: %v", err)
		}
		if _, err := read(s, "good", ""); err == nil {
			t.Error("no passphrase opens it")
		}
	})
}

// broken has some bytes and then an error.
type broken struct{ io.Reader }

func (b broken) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		err = errors.New("the disk is gone")
	}
	return n, err
}

// A copy that isn't the whole backup is none.
func TestPutOfAnotherSize(t *testing.T) {
	t.Parallel()
	big := noise(2*testPart + 1000)
	has := func(content []byte) func() io.Reader {
		return func() io.Reader { return bytes.NewReader(content) }
	}
	for name, tt := range map[string]struct {
		r       func() io.Reader
		size    int64
		wantErr string
	}{
		"shorter":               {has(big[:1000]), 1001, errSize.Error()},
		"longer":                {has(big[:1001]), 1000, errSize.Error()},
		"longer than a chunk":   {has(big[:64<<10+1]), 64 << 10, errSize.Error()},
		"shorter, in parts":     {has(big[:len(big)-1]), int64(len(big)), errSize.Error()},
		"longer, in parts":      {has(big), int64(len(big)) - 1, errSize.Error()},
		"unreadable":            {func() io.Reader { return broken{bytes.NewReader(big[:1000])} }, 1000, "the disk is gone"},
		"unreadable after some": {func() io.Reader { return broken{bytes.NewReader(big[:testPart+1000])} }, int64(len(big)), "the disk is gone"},
	} {
		t.Run(name, func(t *testing.T) {
			eachKind(t, func(t *testing.T, at place, s *Storage) {
				err := s.Put(t.Context(), "copy", tt.r(), tt.size, passphrase)
				if err == nil || err.Error() != tt.wantErr {
					t.Errorf("Put = %v, want %q", err, tt.wantErr)
				}
				if files, uploads := at.Files(), at.Uploads(); len(files) != 0 || uploads != nil {
					t.Errorf("%d files and the uploads %v are left", len(files), uploads)
				}
			})
		})
	}
}

// before makes bucket answer the requests that match in another way, the first
// times of them, and returns when each of them came.
func before(bucket *offsitetest.S3, match func(*http.Request) bool, times int, instead http.HandlerFunc) *[]time.Duration {
	start, came := time.Now(), new([]time.Duration)
	bucket.Before = func(w http.ResponseWriter, r *http.Request) bool {
		if !match(r) {
			return false
		}
		*came = append(*came, time.Since(start))
		if len(*came) > times {
			return false
		}
		instead(w, r)
		return true
	}
	return came
}

func refuse(status int, code, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { offsitetest.Refuse(w, status, code, message) }
}

func hangs(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func secondPart(r *http.Request) bool { return r.URL.Query().Get("partNumber") == "2" }
func completes(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Query().Has("uploadId")
}

func TestPutTriesAgain(t *testing.T) {
	t.Parallel()
	const always = 100
	tests := []struct {
		name     string
		match    func(*http.Request) bool
		times    int
		instead  http.HandlerFunc
		wantCame []time.Duration
		wantErr  string // "" for none
	}{
		{name: "busy, then not", match: secondPart, times: 2, instead: refuse(503, "SlowDown", "Please reduce your request rate."),
			wantCame: []time.Duration{0, retryWait, 2 * retryWait}},
		{name: "always busy", match: secondPart, times: always, instead: refuse(503, "SlowDown", "Please reduce your request rate."),
			wantCame: []time.Duration{0, retryWait, 2 * retryWait}, wantErr: "503 SlowDown: Please reduce your request rate."},
		{name: "too many requests", match: secondPart, times: 1, instead: refuse(429, "", ""), wantCame: []time.Duration{0, retryWait}},
		{name: "S3 waited too long", match: secondPart, times: 1, instead: refuse(400, "RequestTimeout", "x"), wantCame: []time.Duration{0, retryWait}},
		{name: "it hangs once", match: secondPart, times: 1, instead: hangs, wantCame: []time.Duration{0, idle + retryWait}},
		{name: "it hangs", match: secondPart, times: always, instead: hangs,
			wantCame: []time.Duration{0, idle + retryWait, 2 * (idle + retryWait)}, wantErr: "the storage did nothing for 2m0s"},
		{name: "no space left", match: secondPart, times: always, instead: refuse(507, "InsufficientStorage", "The disk is full"),
			wantCame: []time.Duration{0, retryWait, 2 * retryWait}, wantErr: "507 InsufficientStorage: The disk is full"},
		{name: "refused", match: secondPart, times: always, instead: refuse(403, "AccessDenied", "Access Denied"),
			wantCame: []time.Duration{0}, wantErr: "403 AccessDenied: Access Denied"},
		{name: "refused by something else", match: secondPart, times: always, instead: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte("<html><h1>nginx</h1>"))
		}, wantCame: []time.Duration{0}, wantErr: "413 Request Entity Too Large"},
		{name: "a redirect", match: secondPart, times: always, instead: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://evil.example/")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}, wantCame: []time.Duration{0}, wantErr: "307 Temporary Redirect"},
		{name: "it fails after 200", match: completes, times: always, instead: refuse(200, "InternalError", "We encountered an internal error."),
			wantCame: []time.Duration{0}, wantErr: "200 InternalError: We encountered an internal error."},
		{name: "no upload begins", match: func(r *http.Request) bool { return r.URL.Query().Has("uploads") }, times: always, instead: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<InitiateMultipartUploadResult></InitiateMultipartUploadResult>"))
		}, wantCame: []time.Duration{0}, wantErr: "the storage begins no upload"},
		{name: "a long story", match: completes, times: always, instead: refuse(400, "X", strings.Repeat("x", 1000)),
			wantCame: []time.Duration{0}, wantErr: "400 X: " + strings.Repeat("x", 297)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				bucket := offsitetest.NewS3()
				s, content := open(t, bucket), noise(testPart+1000)
				came := before(bucket, tt.match, tt.times, tt.instead)
				err := s.Put(t.Context(), "copy", bytes.NewReader(content), int64(len(content)), passphrase)
				if got := errText(err); got != tt.wantErr {
					t.Errorf("Put = %q, want %q", got, tt.wantErr)
				}
				if !reflect.DeepEqual(*came, tt.wantCame) {
					t.Errorf("requests after %v, want %v", *came, tt.wantCame)
				}
				if left := bucket.Uploads(); left != nil {
					t.Errorf("uploads are left: %v", left)
				}
				got, err := read(s, "copy", passphrase)
				if stored := err == nil && bytes.Equal(got, content); stored != (tt.wantErr == "") {
					t.Errorf("afterwards the copy has %d bytes, %v", len(got), err)
				}
			})
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A slow line is no reason to give up, as long as something moves.
func TestSlowIsNotIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bucket := offsitetest.NewS3()
		s, content := open(t, bucket), noise(1<<20)
		slowly := func(r io.Reader) []byte {
			var all []byte
			for buf := make([]byte, 100_000); ; {
				n, err := r.Read(buf)
				if all = append(all, buf[:n]...); err != nil {
					return all
				}
				time.Sleep(idle - time.Second)
			}
		}
		bucket.Before = func(_ http.ResponseWriter, r *http.Request) bool {
			r.Body = io.NopCloser(bytes.NewReader(slowly(r.Body)))
			return false
		}
		put(t, s, "copy", content)
		bucket.Before = nil
		f, err := s.Get(t.Context(), "copy", passphrase)
		if err != nil {
			t.Fatal(err)
		}
		if got := slowly(f); !bytes.Equal(got, content) || time.Since(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)) < 20*time.Minute {
			t.Errorf("read %d bytes in %v", len(got), time.Since(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)))
		}
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
}

// A download that stops halfway ends too.
func TestGetFromAStorageThatStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bucket := offsitetest.NewS3()
		content := noise(1 << 20)
		put(t, open(t, bucket), "copy", content)
		s, err := Client{Transport: stopping{bucket}, WorkFactor: cheap}.Open(Target{
			Kind: S3, Address: "https://s3.example", Region: bucket.Region, Folder: bucket.Bucket, Username: bucket.Key, Secret: bucket.Secret,
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := read(s, "copy", passphrase)
		if !errors.Is(err, idleError(idle)) || len(got) == 0 || !bytes.HasPrefix(content, got) {
			t.Errorf("read %d bytes, %v", len(got), err)
		}
	})
}

// stopping has half of each answer, and then nothing until its request ends.
type stopping struct{ http.RoundTripper }

func (s stopping) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.RoundTripper.RoundTrip(r)
	if err == nil {
		half := io.LimitReader(resp.Body, resp.ContentLength/2)
		if resp.ContentLength < 0 {
			half = io.LimitReader(resp.Body, 500_000)
		}
		resp.Body = io.NopCloser(io.MultiReader(half, untilDone{r.Context()}))
	}
	return resp, err
}

type untilDone struct{ ctx context.Context }

func (u untilDone) Read([]byte) (int, error) {
	<-u.ctx.Done()
	return 0, u.ctx.Err()
}

func TestPutEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bucket := offsitetest.NewS3()
		s, content := open(t, bucket), noise(testPart+1000)
		before(bucket, secondPart, 100, refuse(503, "SlowDown", ""))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := s.Put(ctx, "copy", bytes.NewReader(content), int64(len(content)), passphrase)
		if !errors.Is(err, context.DeadlineExceeded) || bucket.Uploads() != nil {
			t.Errorf("Put = %v, and leaves the uploads %v", err, bucket.Uploads())
		}
	})
}

// What an admin got wrong is in the error, and what they typed is not.
func TestWrongSettings(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*Target)
		want   string
	}{
		"key":    {func(t *Target) { t.Username = "GKs3cret" }, "403 InvalidAccessKeyId: The access key does not exist in our records."},
		"secret": {func(t *Target) { t.Secret = "s3cret" }, "403 SignatureDoesNotMatch: The request signature we calculated does not match the signature you provided."},
		"region": {func(t *Target) { t.Region = "auto" }, "403 AuthorizationHeaderMalformed: the region is wrong; expecting 'garage'"},
		"bucket": {func(t *Target) { t.Folder = "other" }, "404 NoSuchBucket: The specified bucket does not exist"},
	} {
		bucket := offsitetest.NewS3()
		target := Target{Kind: S3, Address: "https://s3.example", Region: bucket.Region, Folder: bucket.Bucket, Username: bucket.Key, Secret: bucket.Secret}
		tt.change(&target)
		s := openAt(t, bucket, target)
		if err := s.Check(t.Context(), "a1/test", passphrase); errText(err) != "store a test file: "+tt.want {
			t.Errorf("another %s: Check = %v", name, err)
		}
		if _, err := s.Get(t.Context(), "a1/copy", passphrase); errText(err) != tt.want {
			t.Errorf("another %s: Get = %v", name, err)
		}
	}
	if _, err := (Client{}).Open(Target{Kind: "ftp"}); err == nil {
		t.Error("ftp is a kind of storage")
	}
}

func TestStorageThatIsNotThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := Client{Transport: nobody{}, WorkFactor: cheap}.Open(Target{Kind: S3, Address: "https://s3.example", Region: "x", Folder: "b", Username: "GKs3cret", Secret: "s3cret"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(t.Context(), "copy"); errText(err) != "connection refused" {
			t.Errorf("Delete = %v", err)
		}
	})
}

func TestStorageThatHangsUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := Client{Transport: hangingUp{}, WorkFactor: cheap}.Open(Target{Kind: S3, Address: "https://s3.example", Region: "x", Folder: "b", Username: "GKs3cret", Secret: "s3cret"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(t.Context(), "copy"); !errors.Is(err, errHungUp) || errors.Is(err, io.EOF) {
			t.Errorf("Delete = %v", err)
		}
	})
}

type hangingUp struct{}

func (hangingUp) RoundTrip(*http.Request) (*http.Response, error) { return nil, io.EOF }

type nobody struct{}

func (nobody) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

// A redirect is followed neither with a file nor to one.
func TestGetFollowsNoRedirect(t *testing.T) {
	bucket := offsitetest.NewS3()
	came := before(bucket, func(*http.Request) bool { return true }, 100, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://evil.example/")
		w.WriteHeader(http.StatusFound)
	})
	if _, err := open(t, bucket).Get(t.Context(), "copy", passphrase); errText(err) != "302 Found" || len(*came) != 1 {
		t.Errorf("Get = %v after %d requests", err, len(*came))
	}
}

func TestList(t *testing.T) {
	bucket := offsitetest.NewS3()
	bucket.Page = 2
	var want []File
	for i := range 5 {
		name := fmt.Sprintf("a1/7/%d süd+ost & 100%%.age", i)
		bucket.Put(name, make([]byte, i))
		want = append(want, File{Name: name, Size: int64(i)})
	}
	bucket.Put("a1/../../etc/passwd", nil)
	bucket.Put("a1//x", nil)
	bucket.Put("b2/7/x", nil)
	s := open(t, bucket)
	if got, err := s.List(t.Context(), "a1/"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("List = %v, %v", got, err)
	}
	if got, err := s.List(t.Context(), "c3/"); err != nil || got != nil {
		t.Errorf("List of nothing = %v, %v", got, err)
	}
}

func TestListWithoutEnd(t *testing.T) {
	bucket := offsitetest.NewS3()
	bucket.Page = 1
	for i := range maxLists + 1 {
		bucket.Put(fmt.Sprintf("a1/%04d", i), nil)
	}
	if got, err := open(t, bucket).List(t.Context(), "a1/"); err == nil || got != nil {
		t.Errorf("List = %d files, %v", len(got), err)
	}
}

func TestNamesAndDelete(t *testing.T) {
	eachKind(t, func(t *testing.T, at place, s *Storage) {
		names := []string{"a1/7/x.age", "a b+c%2F$&=;:@,~'()*!/ü", "a1/7/x.age2"}
		for _, name := range names {
			put(t, s, name, []byte(name))
		}
		if got := slices.Sorted(maps.Keys(at.Files())); !reflect.DeepEqual(got, slices.Sorted(slices.Values(names))) {
			t.Errorf("stored as %q", got)
		}
		for _, name := range names[:2] {
			if got, err := read(s, name, passphrase); err != nil || string(got) != name {
				t.Errorf("%s has %q, %v", name, got, err)
			}
			for range 2 { // the second time it is gone already
				if err := s.Delete(t.Context(), name); err != nil {
					t.Errorf("Delete %s = %v", name, err)
				}
			}
		}
		if got := slices.Collect(maps.Keys(at.Files())); !reflect.DeepEqual(got, names[2:]) {
			t.Errorf("left are %q", got)
		}
	})
}

// S3 itself says nothing of a file that isn't there, and others do.
func TestDeleteWhereThatIsAnError(t *testing.T) {
	bucket := offsitetest.NewS3()
	before(bucket, func(*http.Request) bool { return true }, 1, refuse(404, "NoSuchKey", ""))
	if err := open(t, bucket).Delete(t.Context(), "gone"); err != nil {
		t.Errorf("Delete = %v", err)
	}
}

// A file that is stored again takes the place of the old one.
func TestPutReplaces(t *testing.T) {
	eachKind(t, func(t *testing.T, at place, s *Storage) {
		put(t, s, "a1/7/x", noise(100_000))
		put(t, s, "a1/7/x", []byte("new"))
		if got, err := read(s, "a1/7/x", passphrase); err != nil || string(got) != "new" || len(at.Files()) != 1 {
			t.Errorf("of %d files it has %d bytes, %v", len(at.Files()), len(got), err)
		}
	})
}

// A prefix is the beginning of a name, wherever that ends.
func TestListByPrefix(t *testing.T) {
	eachKind(t, func(t *testing.T, at place, s *Storage) {
		for i, name := range []string{"cblstk-a/7/x", "cblstk-a/7/y", "cblstk-a/8/x", "cblstk-b/7/x", "other/7/x", "cblstk"} {
			at.Put(name, make([]byte, i))
		}
		for prefix, want := range map[string][]File{
			"cblstk-":      {{"cblstk-a/7/x", 0}, {"cblstk-a/7/y", 1}, {"cblstk-a/8/x", 2}, {"cblstk-b/7/x", 3}},
			"cblstk-a/":    {{"cblstk-a/7/x", 0}, {"cblstk-a/7/y", 1}, {"cblstk-a/8/x", 2}},
			"cblstk-a/7/y": {{"cblstk-a/7/y", 1}},
			"cblstk-c/":    nil,
		} {
			got, err := s.List(t.Context(), prefix)
			slices.SortFunc(got, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("List %s = %v, %v; want %v", prefix, got, err, want)
			}
		}
	})
}

// cutShort begins an upload of name that nobody ends, as a crash would.
func cutShort(t *testing.T, s *Storage, name string) {
	t.Helper()
	if err := s.at.(*s3).ask(t.Context(), request{method: http.MethodPost, name: name, query: map[string][]string{"uploads": {""}}}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestClean(t *testing.T) {
	bucket := offsitetest.NewS3()
	bucket.Page = 2
	s := open(t, bucket)
	put(t, s, "a1/7/whole", []byte("x"))
	for _, name := range []string{"a1/7/x", "a1/7/x", "a1/7/y", "a1/8/x", "a1/9/x", "b2/7/x"} {
		cutShort(t, s, name)
	}
	if err := s.Clean(t.Context(), "a1/"); err != nil {
		t.Errorf("Clean = %v", err)
	}
	if left := bucket.Uploads(); !reflect.DeepEqual(left, []string{"b2/7/x"}) || len(bucket.Files()) != 1 {
		t.Errorf("left are %v and %d files", left, len(bucket.Files()))
	}
}

// Someone else's upload is not ours to end, whatever the storage says.
func TestCleanOnlyWhatItAskedFor(t *testing.T) {
	bucket := offsitetest.NewS3()
	s := open(t, bucket)
	cutShort(t, s, "b2/7/x")
	bucket.Before = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodDelete {
			t.Errorf("it ends the upload of %s", r.URL.Path)
		}
		return false
	}
	before(bucket, func(r *http.Request) bool { return r.Method == http.MethodGet }, 1, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<ListMultipartUploadsResult><Upload><Key>b2/7/x</Key><UploadId>up+load/1</UploadId></Upload></ListMultipartUploadsResult>`))
	})
	if err := s.Clean(t.Context(), "a1/"); err == nil || len(bucket.Uploads()) != 1 {
		t.Errorf("Clean = %v, left are %v", err, bucket.Uploads())
	}
}

// A storage that never ends its lists doesn't keep cblstk busy forever.
func TestCleanEnds(t *testing.T) {
	bucket := offsitetest.NewS3()
	bucket.Before = func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = w.Write([]byte(`<ListMultipartUploadsResult><IsTruncated>true</IsTruncated></ListMultipartUploadsResult>`))
		return true
	}
	if err := open(t, bucket).Clean(t.Context(), "a1/"); err == nil {
		t.Error("Clean = nil")
	}
}

func TestCheck(t *testing.T) {
	is := func(method string) func(*http.Request) bool {
		return func(r *http.Request) bool { return r.Method == method }
	}
	denied := refuse(403, "AccessDenied", "Access Denied")
	tests := []struct {
		name     string
		match    func(*http.Request) bool
		instead  http.HandlerFunc
		want     string
		wantLeft int
	}{
		{name: "all works", match: is("none")},
		{name: "it can't write", match: is(http.MethodPut), instead: denied, want: "store a test file: 403 AccessDenied: Access Denied"},
		{name: "it can't read", match: is(http.MethodGet), instead: denied, want: "read the test file: 403 AccessDenied: Access Denied"},
		{name: "it can't list", match: func(r *http.Request) bool { return r.URL.Query().Has("list-type") }, instead: denied, want: "list the test file: 403 AccessDenied: Access Denied"},
		{name: "it lists nothing", match: func(r *http.Request) bool { return r.URL.Query().Has("list-type") }, instead: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<ListBucketResult></ListBucketResult>"))
		}, want: errOther.Error()},
		{name: "it can't delete", match: is(http.MethodDelete), instead: denied, want: "delete the test file: 403 AccessDenied: Access Denied", wantLeft: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bucket := offsitetest.NewS3()
			before(bucket, tt.match, 100, tt.instead)
			if err := open(t, bucket).Check(t.Context(), "a1/test", passphrase); errText(err) != tt.want {
				t.Errorf("Check = %v, want %q", err, tt.want)
			}
			if left := bucket.Files(); len(left) != tt.wantLeft {
				t.Errorf("%d files are left", len(left))
			}
		})
	}
}

// The storage gives back what an earlier test stored.
func TestCheckReadsWhatItWrote(t *testing.T) {
	bucket := offsitetest.NewS3()
	s := open(t, bucket)
	put(t, s, "a1/test", []byte("A test by cblstk: earlier"))
	earlier := bucket.Files()["a1/test"]
	before(bucket, func(r *http.Request) bool { return r.Method == http.MethodGet && !r.URL.Query().Has("list-type") }, 100,
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(earlier) })
	if err := s.Check(t.Context(), "a1/test", passphrase); !errors.Is(err, errOther) {
		t.Errorf("Check = %v", err)
	}
}

// BenchmarkPassphrase is what each copy and each restore costs, for a moment.
func BenchmarkPassphrase(b *testing.B) {
	b.ReportAllocs()
	bucket := offsitetest.NewS3()
	s, err := Client{Transport: bucket}.Open(Target{Kind: S3, Address: "https://s3.example", Region: bucket.Region, Folder: bucket.Bucket, Username: bucket.Key, Secret: bucket.Secret})
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if err := s.Put(b.Context(), "copy", strings.NewReader("x"), 1, passphrase); err != nil {
			b.Fatal(err)
		}
	}
}
