package offsite

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxParts = 10_000 // of one file, as S3 and Nextcloud have it
	maxLists = 200    // answers of 1000 files each
)

// s3 is a bucket of an S3 service.
type s3 struct {
	target Target
	part   int64 // the least size of a part
	caller
}

func newS3(t Target, transport http.RoundTripper, part int64) *s3 {
	return &s3{target: t, part: part, caller: newCaller(transport)}
}

func (s *s3) put(ctx context.Context, name string, r io.Reader, size int64) error {
	part := make([]byte, min(size, partSizeOf(size, s.part)))
	if size > int64(len(part)) {
		return s.putParts(ctx, name, r, size, part)
	}
	if _, err := io.ReadFull(r, part); err != nil {
		return err
	}
	return s.ask(ctx, request{method: http.MethodPut, name: name, body: part}, nil)
}

// partSizeOf is how long the parts of a file of size bytes are, at least least: all
// the same but the last, as R2 wants it.
func partSizeOf(size, least int64) int64 {
	const step = 1 << 20
	return max(least, (size/maxParts/step+1)*step)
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
		last, cancel := lastWords(ctx)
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
	return nil, errTooMany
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
	var resp *http.Response
	err := again(ctx, func() (err error) {
		resp, err = s.try(ctx, r)
		return err
	}, answerPasses)
	return resp, err
}

func (s *s3) try(ctx context.Context, r request) (*http.Response, error) {
	address := s.target.Address + "/" + s.target.Folder
	if r.name != "" {
		address += "/" + escape(r.name)
	}
	if len(r.query) > 0 {
		address += "?" + escapeQuery(r.query.Encode())
	}
	return s.call(ctx, call{
		method: r.method, address: address, body: bytes.NewReader(r.body), size: int64(len(r.body)),
		prepare: func(req *http.Request) { s.target.sign(req, r.body, time.Now()) }, refused: refused,
	})
}

// refused reads why data is no success. Not all that answer say it as S3 does.
func refused(status int, data []byte) refusal {
	r := refusal{status: status}
	_ = xml.Unmarshal(data, &r)
	return r
}
