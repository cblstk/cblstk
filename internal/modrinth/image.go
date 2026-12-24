package modrinth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const (
	maxImage     = 8 << 20
	maxImagePath = 512
	imagesAtOnce = 8
	// sniffed is how much of a file http.DetectContentType looks at.
	sniffed = 512
)

var (
	// ErrInvalidImage is ParseImage's error.
	ErrInvalidImage = errors.New("not the path of an image on Modrinth")
	// ErrNoImage means a file is no image that a page can show.
	ErrNoImage = errors.New("not an image")
)

// imageTypes are the images a page can show. SVG is not one of them: it can
// hold scripts.
var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// Image is a picture among Modrinth's own files. Only ParseImage makes one,
// so it never leads anywhere else.
type Image struct{ path string }

// ParseImage reads the path of an image, as Image.Path gives it.
func ParseImage(p string) (Image, error) {
	unsafe := func(r rune) bool { return r == '\\' || unicode.IsControl(r) }
	if !strings.HasPrefix(p, "/data/") || path.Clean(p) != p || len(p) > maxImagePath || strings.ContainsFunc(p, unsafe) {
		return Image{}, fmt.Errorf("%w: %q", ErrInvalidImage, p)
	}
	return Image{path: p}, nil
}

// ImageAt returns the image at u; ok is false if u is not on Modrinth's own
// host.
func ImageAt(u *url.URL) (i Image, ok bool) {
	if !nodeapi.ContentDownloadable(u) {
		return Image{}, false
	}
	i, err := ParseImage(u.Path)
	return i, err == nil
}

// imageAt is ImageAt for what Modrinth's API says, zero if it says nothing.
func imageAt(raw string) Image {
	u, err := url.Parse(raw)
	if err != nil {
		return Image{}
	}
	i, _ := ImageAt(u)
	return i
}

// Path is where the image is among the files, "" for none.
func (i Image) Path() string { return i.path }

// Picture is an image that is being read. Whoever has it closes it.
type Picture struct {
	Type string // image/...
	Size int64
	io.Reader
	close func() error
}

// NewPicture is a picture of size bytes in body, which close ends.
func NewPicture(kind string, size int64, body io.Reader, close func() error) Picture {
	return Picture{Type: kind, Size: size, Reader: body, close: close}
}

// Close ends the reading, and makes room for another image.
func (p Picture) Close() error { return p.close() }

// Image opens i. Only so many are open at a time: another one waits until
// there is room, or ctx ends.
func (c *Client) Image(ctx context.Context, i Image) (Picture, error) {
	select {
	case c.images <- struct{}{}:
	case <-ctx.Done():
		return Picture{}, ctx.Err()
	}
	done := func() { <-c.images }
	p, err := c.open(ctx, i)
	if err != nil {
		done()
		return Picture{}, fmt.Errorf("image on Modrinth: %w", err)
	}
	file := p.close
	p.close = func() error {
		defer done()
		return file()
	}
	return p, nil
}

// open is Image, however many are open.
func (c *Client) open(ctx context.Context, i Image) (Picture, error) {
	at := url.URL{Path: i.path}
	file, size, err := c.site.Open(ctx, c.Files+at.EscapedPath(), maxImage)
	if errors.Is(err, metadata.ErrNotFound) {
		return Picture{}, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	if err != nil {
		return Picture{}, err
	}
	body := bufio.NewReaderSize(file, sniffed)
	start, _ := body.Peek(sniffed) // a small file ends sooner; what fails, fails again when it is read
	kind := http.DetectContentType(start)
	if !slices.Contains(imageTypes, kind) {
		_ = file.Close()
		return Picture{}, fmt.Errorf("%w: %s is %s", ErrNoImage, i.path, kind)
	}
	return NewPicture(kind, size, body, file.Close), nil
}
