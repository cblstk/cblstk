package metadata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
)

const (
	// window is how much of a file one request of a Ranged asks for.
	window = 1 << 20
	// maxRanged caps what one Ranged reads in all.
	maxRanged = MaxBytes
)

// Ranged is a big file of which only parts are read, such as the directory
// of an archive. It keeps the part it read last, so that reads close to each
// other are one request.
type Ranged struct {
	fetch func(from, to int64) ([]byte, error)
	size  int64

	mu    sync.Mutex
	part  []byte
	start int64 // where part is in the file
	left  int64 // how much may still be read
}

// Ranged returns the file at url, of size bytes, until ctx ends. A source
// that has a file of another size, or that sends anything but the part asked
// for, is an error; so is a redirect.
func (c Client) Ranged(ctx context.Context, url string, size int64) *Ranged {
	fetch := func(from, to int64) ([]byte, error) { return c.part(ctx, url, from, to, size) }
	return &Ranged{fetch: fetch, size: size, left: maxRanged}
}

// ReadAt is io.ReaderAt's.
func (r *Ranged) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("a read before the start of the file")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= r.size {
			return n, io.EOF
		}
		if err := r.load(at); err != nil {
			return n, err
		}
		n += copy(p[n:], r.part[at-r.start:])
	}
	return n, nil
}

// load has part hold the byte at, which is in the file. The last window of
// the file is read as one.
func (r *Ranged) load(at int64) error {
	if r.start <= at && at < r.start+int64(len(r.part)) {
		return nil
	}
	from := min(at, max(0, r.size-window))
	to := min(r.size, from+window)
	if to-from > r.left {
		return fmt.Errorf("more than %d bytes to read", int64(maxRanged))
	}
	part, err := r.fetch(from, to)
	if err != nil {
		return err
	}
	r.part, r.start, r.left = part, from, r.left-(to-from)
	return nil
}

// part returns the bytes from up to, not including, to of the file at url.
func (c Client) part(ctx context.Context, url string, from, to, size int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := c.file(ctx, url, fmt.Sprintf("bytes=%d-%d", from, to-1))
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data := make([]byte, to-from)
	switch want := fmt.Sprintf("bytes %d-%d/%d", from, to-1, size); {
	case resp.StatusCode != http.StatusPartialContent:
		if err = answered(resp); err == nil {
			err = errors.New("the source sends no parts of a file")
		}
	case resp.Header.Get("Content-Range") != want:
		err = fmt.Errorf("the source sent %q, not %q", resp.Header.Get("Content-Range"), want)
	default:
		if _, err = io.ReadFull(resp.Body, data); errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF // io.EOF would be the end of the file
		}
	}
	if err != nil {
		return nil, fmt.Errorf("part of %s: %w", url, err)
	}
	return data, nil
}
