package offsite

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

const (
	partSize  = 16 << 20 // bytes; a part is kept in memory, and more is sent in one of those at a time
	maxParts  = 10_000   // of one file, as S3 has it
	maxLists  = 200      // answers of 1000 files each
	maxAnswer = 8 << 20  // bytes, of all but a file

	tries     = 3 // for each request
	retryWait = 5 * time.Second
	idle      = 2 * time.Minute // without a byte sent or received
)

var errIdle = fmt.Errorf("the storage did nothing for %v", idle)

// s3 is a bucket of an S3 service.
type s3 struct {
	target Target
	client *http.Client
}

func newS3(t Target, transport http.RoundTripper) *s3 {
	return &s3{target: t, client: &http.Client{
		Transport: transport,
		// A redirect could lead anywhere, and is not what was signed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *s3) put(ctx context.Context, name string, r io.Reader, size int64) error {
	part := make([]byte, min(size, partSizeOf(size)))
	if size > int64(len(part)) {
		return s.putParts(ctx, name, r, size, part)
	}
	if _, err := io.ReadFull(r, part); err != nil {
		return err
	}
	return s.ask(ctx, request{method: http.MethodPut, name: name, body: part}, nil)
}

// partSizeOf is how long the parts of a file of size bytes are: all the same but
// the last, as R2 wants it.
func partSizeOf(size int64) int64 {
	const step = 1 << 20
	return max(partSize, (size/maxParts/step+1)*step)
}

// putParts stores a file in parts, each read into part. They are a file only
// once the upload is completed.
func (s *s3) putParts(ctx context.Context, name string, r io.Reader, size int64, part []byte) error {
	var begun struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		UploadID string   `xml:"UploadId"`
	}
	if err := s.ask(ctx, request{method: http.MethodPost, name: name, query: url.Values{"uploads": {""}}}, &begun); err != nil {
		return err
	}
	if begun.UploadID == "" {
		return errors.New("the storage begins no upload")
	}
	err := s.sendParts(ctx, name, begun.UploadID, r, size, part)
	if err != nil {
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = s.abort(last, name, begun.UploadID) // clean does it otherwise
	}
	return err
}

func (s *s3) sendParts(ctx context.Context, name, upload string, r io.Reader, size int64, part []byte) error {
	type sent struct {
		PartNumber int
		ETag       string
	}
	var all struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Part    []sent
	}
	for number := 1; size > 0; number++ {
		part = part[:min(size, int64(len(part)))]
		if _, err := io.ReadFull(r, part); err != nil {
			return err
		}
		size -= int64(len(part))
		query := url.Values{"uploadId": {upload}, "partNumber": {strconv.Itoa(number)}}
		resp, err := s.do(ctx, request{method: http.MethodPut, name: name, query: query, body: part})
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		all.Part = append(all.Part, sent{PartNumber: number, ETag: resp.Header.Get("ETag")})
	}
	body, err := xml.Marshal(all)
	if err != nil {
		return err
	}
	// S3 can answer 200 and then fail: only this element means that it worked.
	var completed struct {
		XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
	}
	return s.ask(ctx, request{method: http.MethodPost, name: name, query: url.Values{"uploadId": {upload}}, body: body}, &completed)
}

func (s *s3) abort(ctx context.Context, name, upload string) error {
	return missing(s.ask(ctx, request{method: http.MethodDelete, name: name, query: url.Values{"uploadId": {upload}}}, nil))
}

func (s *s3) get(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := s.do(ctx, request{method: http.MethodGet, name: name})
	if r, ok := errors.AsType[refusal](err); ok && r.Code == "NoSuchKey" {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (s *s3) delete(ctx context.Context, name string) error {
	return missing(s.ask(ctx, request{method: http.MethodDelete, name: name}, nil))
}

// missing is err, unless that says that what was to be deleted isn't there.
func missing(err error) error {
	if r, ok := errors.AsType[refusal](err); ok && (r.Code == "NoSuchKey" || r.Code == "NoSuchUpload") {
		return nil
	}
	return err
}

func (s *s3) list(ctx context.Context, prefix string) ([]File, error) {
	var files []File
	query := url.Values{"list-type": {"2"}, "prefix": {prefix}}
	for range maxLists {
		var page struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []struct {
				Key  string
				Size int64
			}
			NextContinuationToken string
		}
		if err := s.ask(ctx, request{method: http.MethodGet, query: query}, &page); err != nil {
			return nil, err
		}
		for _, c := range page.Contents {
			files = append(files, File{Name: c.Key, Size: c.Size})
		}
		if page.NextContinuationToken == "" {
			return files, nil
		}
		query.Set("continuation-token", page.NextContinuationToken)
	}
	return nil, errors.New("the storage has too many files")
}

// clean asks for the first uploads again and again, since those it was told of
// are gone by then.
func (s *s3) clean(ctx context.Context, prefix string) error {
	for range maxLists {
		var page struct {
			XMLName xml.Name `xml:"ListMultipartUploadsResult"`
			Upload  []struct {
				Key      string
				UploadID string `xml:"UploadId"`
			}
			IsTruncated bool
		}
		query := url.Values{"uploads": {""}, "prefix": {prefix}}
		if err := s.ask(ctx, request{method: http.MethodGet, query: query}, &page); err != nil {
			return err
		}
		for _, u := range page.Upload {
			if !strings.HasPrefix(u.Key, prefix) {
				return errors.New("the storage lists uploads that it was not asked for")
			}
			if err := s.abort(ctx, u.Key, u.UploadID); err != nil {
				return err
			}
		}
		if !page.IsTruncated {
			return nil
		}
	}
	return errors.New("the storage has too many uploads")
}

// request is a request about the file name, or about the bucket if that is "".
type request struct {
	method, name string
	query        url.Values
	body         []byte
}

// refusal is an answer that isn't a success, as S3 says why.
type refusal struct {
	XMLName xml.Name `xml:"Error"`
	status  int
	Code    string
	Message string
}

func (r refusal) Error() string {
	why := cmp.Or(r.Code, http.StatusText(r.status))
	if r.Message != "" {
		why += ": " + r.Message
	}
	return fmt.Sprintf("%d %.300s", r.status, why)
}

// passes is whether the same request may work later.
func (r refusal) passes() bool {
	return r.status == http.StatusTooManyRequests || r.status >= http.StatusInternalServerError || r.Code == "RequestTimeout"
}

// ask sends r and reads the answer, which is XML, into answer unless that is nil.
func (s *s3) ask(ctx context.Context, r request, answer any) error {
	resp, err := s.do(ctx, r)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if answer == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return err
	}
	if err := xml.Unmarshal(data, answer); err != nil {
		return refused(resp.StatusCode, data)
	}
	return nil
}

// do sends r and returns the answer, if it is a success. It tries again when
// that may help.
func (s *s3) do(ctx context.Context, r request) (*http.Response, error) {
	for left := tries - 1; ; left-- {
		resp, err := s.try(ctx, r)
		if err == nil {
			return resp, nil
		}
		if r, ok := errors.AsType[refusal](err); left == 0 || ok && !r.passes() {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retryWait):
		}
	}
}

func (s *s3) try(ctx context.Context, r request) (*http.Response, error) {
	address := s.target.Address + "/" + s.target.Folder
	if r.name != "" {
		address += "/" + escape(r.name)
	}
	if len(r.query) > 0 {
		address += "?" + escapeQuery(r.query.Encode())
	}
	limited, w := watch(ctx)
	req, err := http.NewRequestWithContext(limited, r.method, address, nil)
	if err != nil {
		w.stop()
		return nil, withoutAddress(err)
	}
	s.target.sign(req, r.body, time.Now())
	req.Header.Set("User-Agent", version.UserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	if len(r.body) > 0 {
		req.Body, req.ContentLength = io.NopCloser(watched{bytes.NewReader(r.body), w}), int64(len(r.body))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		w.stop()
		return nil, w.why(withoutAddress(err))
	}
	resp.Body = body{watched{resp.Body, w}, resp.Body}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		_ = resp.Body.Close()
		return nil, refused(resp.StatusCode, data)
	}
	return resp, nil
}

// refused reads why data is no success. Not all that answer say it as S3 does.
func refused(status int, data []byte) refusal {
	r := refusal{status: status}
	_ = xml.Unmarshal(data, &r)
	return r
}

// withoutAddress is err without the address that net/http puts in front.
func withoutAddress(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}

// watcher ends a request in which nothing moves, however long all of it takes.
type watcher struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
}

func watch(ctx context.Context) (context.Context, watcher) {
	limited, cancel := context.WithCancelCause(ctx)
	return limited, watcher{limited, cancel, time.AfterFunc(idle, func() { cancel(errIdle) })}
}

func (w watcher) stop() {
	w.timer.Stop()
	w.cancel(nil)
}

// why is err, or errIdle if that is what ended the request.
func (w watcher) why(err error) error {
	if errors.Is(context.Cause(w.ctx), errIdle) {
		return errIdle
	}
	return err
}

// watched is what a request sends or receives, seen by its watcher.
type watched struct {
	r io.Reader
	w watcher
}

func (b watched) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.w.timer.Reset(idle)
	if err != nil && !errors.Is(err, io.EOF) {
		err = b.w.why(err)
	}
	return n, err
}

// body is an answer. Closing it ends its request.
type body struct {
	watched
	io.Closer
}

func (b body) Close() error {
	err := b.Closer.Close()
	b.w.stop()
	return err
}
