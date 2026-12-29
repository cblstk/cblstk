// Package offsitetest has storage for off-site backups in memory, for tests.
package offsitetest

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const minPart = 5 << 20 // of every part but the last, as S3 has it

// S3 is an S3 service with one bucket, strict as S3, R2 and Garage are
// together. It is an http.Handler, and an http.RoundTripper that needs no
// network.
type S3 struct {
	Region, Bucket, Key, Secret string
	Page                        int // how many files or uploads a list has at most
	// Before sees every request first, and answers in its place if it returns
	// true.
	Before func(w http.ResponseWriter, r *http.Request) bool

	mu      sync.Mutex
	files   map[string][]byte
	uploads map[string]*upload
	begun   int
}

type upload struct {
	name  string
	parts map[int][]byte
}

// NewS3 returns an empty bucket.
func NewS3() *S3 {
	return &S3{
		Region: "garage", Bucket: "backups", Key: "GK31c2f218a2e44f485b94239e", Secret: "b892c0665f0ada8a4755dae98baa3b133590e11dae3bcc1f9d769d67f16c3835",
		Page: 1000, files: map[string][]byte{}, uploads: map[string]*upload{},
	}
}

// Files returns what is in the bucket.
func (s *S3) Files() map[string][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.files)
}

// Put puts a file in the bucket.
func (s *S3) Put(name string, content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = content
}

// Uploads returns the names of the uploads that were begun and neither
// completed nor aborted, sorted.
func (s *S3) Uploads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, u := range s.uploads {
		names = append(names, u.name)
	}
	slices.Sort(names)
	return names
}

// RoundTrip answers r.
func (s *S3) RoundTrip(r *http.Request) (*http.Response, error) { return roundTrip(s, r) }

// roundTrip has h answer r.
func roundTrip(h http.Handler, r *http.Request) (*http.Response, error) {
	if r.Body == nil {
		r.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

func (s *S3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.Before != nil && s.Before(w, r) {
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return // the client is gone
	}
	if code, why := s.refuses(r, body); code != "" {
		Refuse(w, http.StatusForbidden, code, why)
		return
	}
	bucket, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != s.Bucket {
		Refuse(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	switch {
	case name == "" && r.Method == http.MethodGet && q.Has("uploads"):
		s.listUploads(w, q)
	case name == "" && r.Method == http.MethodGet && q.Get("list-type") == "2":
		s.list(w, q)
	case r.Method == http.MethodPost && q.Has("uploads"):
		s.begun++
		id := fmt.Sprintf("up+load/%d", s.begun)
		s.uploads[id] = &upload{name: name, parts: map[int][]byte{}}
		answer(w, "InitiateMultipartUploadResult", "<UploadId>"+id+"</UploadId>")
	case q.Has("uploadId"):
		s.toUpload(w, r, name, body)
	default:
		s.file(w, r, name, body)
	}
}

// Refuse answers w as S3 refuses a request.
func Refuse(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	answer(w, "Error", "<Code>"+code+"</Code><Message>"+text(message)+"</Message>")
}

func (s *S3) file(w http.ResponseWriter, r *http.Request, name string, body []byte) {
	content, ok := s.files[name]
	switch {
	case r.Method == http.MethodPut:
		s.files[name] = body
		w.Header().Set("ETag", etag(body))
	case r.Method == http.MethodDelete:
		delete(s.files, name)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && ok:
		_, _ = w.Write(content)
	case r.Method == http.MethodGet:
		Refuse(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *S3) toUpload(w http.ResponseWriter, r *http.Request, name string, body []byte) {
	id := r.URL.Query().Get("uploadId")
	u := s.uploads[id]
	switch {
	case u == nil || u.name != name:
		Refuse(w, http.StatusNotFound, "NoSuchUpload", "The specified upload does not exist.")
	case r.Method == http.MethodPut:
		number, _ := strconv.Atoi(r.URL.Query().Get("partNumber"))
		u.parts[number] = body
		w.Header().Set("ETag", etag(body))
	case r.Method == http.MethodDelete:
		delete(s.uploads, id)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost:
		content, code := u.complete(body)
		if code != "" {
			Refuse(w, http.StatusBadRequest, code, "The parts are not right")
			return
		}
		s.files[name] = content
		delete(s.uploads, id)
		answer(w, "CompleteMultipartUploadResult", "<Key>"+text(name)+"</Key>")
	}
}

// complete puts the parts that body lists together, or returns why not.
func (u *upload) complete(body []byte) (content []byte, code string) {
	var list struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Part    []struct {
			PartNumber int
			ETag       string
		}
	}
	if err := xml.Unmarshal(body, &list); err != nil || len(list.Part) == 0 || len(list.Part) > 10_000 {
		return nil, "MalformedXML"
	}
	for i, p := range list.Part {
		data, ok := u.parts[p.PartNumber]
		first, last := len(u.parts[1]), i == len(list.Part)-1
		switch {
		case !ok || p.PartNumber != i+1 || p.ETag != etag(data):
			return nil, "InvalidPart"
		case !last && (len(data) < minPart || len(data) != first), last && len(data) > first:
			return nil, "EntityTooSmall"
		}
		content = append(content, data...)
	}
	return content, ""
}

func (s *S3) list(w http.ResponseWriter, q url.Values) {
	names := after(slices.Sorted(maps.Keys(s.files)), q.Get("prefix"), q.Get("continuation-token"))
	var b strings.Builder
	for _, name := range names[:min(len(names), s.Page)] {
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>%d</Size></Contents>", text(name), len(s.files[name]))
	}
	if len(names) > s.Page {
		fmt.Fprintf(&b, "<IsTruncated>true</IsTruncated><NextContinuationToken>%s</NextContinuationToken>", text(names[s.Page-1]))
	}
	answer(w, "ListBucketResult", b.String())
}

func (s *S3) listUploads(w http.ResponseWriter, q url.Values) {
	ids := slices.SortedFunc(maps.Keys(s.uploads), func(a, b string) int {
		return cmp.Or(cmp.Compare(s.uploads[a].name, s.uploads[b].name), cmp.Compare(a, b))
	})
	ids = slices.DeleteFunc(ids, func(id string) bool { return !strings.HasPrefix(s.uploads[id].name, q.Get("prefix")) })
	var b strings.Builder
	for _, id := range ids[:min(len(ids), s.Page)] {
		fmt.Fprintf(&b, "<Upload><Key>%s</Key><UploadId>%s</UploadId></Upload>", text(s.uploads[id].name), id)
	}
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated>", len(ids) > s.Page)
	answer(w, "ListMultipartUploadsResult", b.String())
}

// after returns the names with prefix that come after last.
func after(names []string, prefix, last string) []string {
	return slices.DeleteFunc(names, func(name string) bool { return !strings.HasPrefix(name, prefix) || name <= last })
}

func answer(w io.Writer, root, content string) {
	_, _ = fmt.Fprintf(w, `%s<%s xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</%s>`, xml.Header, root, content, root)
}

func text(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func etag(content []byte) string { return fmt.Sprintf(`"%x"`, md5.Sum(content)) }

// refuses checks who sent r, and that nobody changed it: version 4 of AWS's
// signatures, in the Authorization header. It returns "" if all is well.
func (s *S3) refuses(r *http.Request, body []byte) (code, why string) {
	var key, date, region, signed, signature string
	fields := strings.NewReplacer("Credential=", "", "SignedHeaders=", "", "Signature=", "", ",", " ", "/", " ").Replace(r.Header.Get("Authorization"))
	if n, _ := fmt.Sscanf(fields, "AWS4-HMAC-SHA256 %s %s %s s3 aws4_request %s %s", &key, &date, &region, &signed, &signature); n != 5 {
		return "AccessDenied", "Access Denied"
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(body))
	switch {
	case region != s.Region:
		return "AuthorizationHeaderMalformed", "the region is wrong; expecting '" + s.Region + "'"
	case key != s.Key:
		return "InvalidAccessKeyId", "The access key does not exist in our records."
	case r.Header.Get("X-Amz-Content-Sha256") != hash:
		return "XAmzContentSHA256Mismatch", "The body is not what was signed"
	}
	var query []string
	for name, values := range r.URL.Query() {
		query = append(query, escape(name, "")+"="+escape(values[0], ""))
	}
	slices.Sort(query)
	canonical := r.Method + "\n" + escape(r.URL.Path, "/") + "\n" + strings.Join(query, "&") + "\n"
	for name := range strings.SplitSeq(signed, ";") {
		value := r.Header.Get(name)
		if name == "host" {
			value = cmp.Or(r.Host, r.URL.Host)
		}
		canonical += name + ":" + value + "\n"
	}
	canonical += "\n" + signed + "\n" + hash
	scope := date + "/" + region + "/s3/aws4_request"
	toSign := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", r.Header.Get("X-Amz-Date"), scope, sha256.Sum256([]byte(canonical)))
	sum := []byte("AWS4" + s.Secret)
	for _, part := range []string{date, region, "s3", "aws4_request", toSign} {
		mac := hmac.New(sha256.New, sum)
		mac.Write([]byte(part))
		sum = mac.Sum(nil)
	}
	if !strings.Contains(signed, "host;x-amz-content-sha256;x-amz-date") || hex.EncodeToString(sum) != signature {
		return "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided."
	}
	return "", ""
}

// escape writes every byte of s that isn't unreserved, or in keep, as %XX.
func escape(s, keep string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"
	var b strings.Builder
	for _, c := range []byte(s) {
		if strings.IndexByte(unreserved+keep, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
