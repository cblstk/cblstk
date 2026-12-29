package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// assembling is how long a Nextcloud may take to put the chunks of a file
// together.
const assembling = 10 * time.Minute

// dav is a folder on a WebDAV server.
type dav struct {
	target  Target
	uploads string // the address where a Nextcloud takes files in chunks; "" if it is none
	part    int64  // the least size of a chunk
	caller
}

func newWebDAV(t Target, transport http.RoundTripper, part int64) *dav {
	return &dav{target: t, uploads: uploadsOf(t.Address), part: part, caller: newCaller(transport)}
}

var nextcloud = regexp.MustCompile(`^(.*/remote\.php/dav)/files/([^/]+)(/.*)?$`)

// uploadsOf returns where the Nextcloud that has address takes files in chunks,
// or "" if address isn't of a Nextcloud.
func uploadsOf(address string) string {
	if m := nextcloud.FindStringSubmatch(address); m != nil {
		return m[1] + "/uploads/" + m[2]
	}
	return ""
}

// address is where the file or folder name is.
func (d *dav) address(name string) string {
	return strings.TrimSuffix(d.target.Address+"/"+escape(name), "/")
}

// davRequest is a request about what is at address.
type davRequest struct {
	method, address string
	header          map[string]string
	body            []byte
	wait            time.Duration // 0: idle
}

// do sends r and returns the answer, if it is a success. It tries again when
// that may help.
func (d *dav) do(ctx context.Context, r davRequest) (*http.Response, error) {
	var resp *http.Response
	err := again(ctx, func() (err error) {
		resp, err = d.once(ctx, r, bytes.NewReader(r.body), int64(len(r.body)))
		return err
	}, answerPasses)
	return resp, err
}

// once is do with a body of size bytes, sent once.
func (d *dav) once(ctx context.Context, r davRequest, body io.Reader, size int64) (*http.Response, error) {
	return d.call(ctx, call{
		method: r.method, address: r.address, body: body, size: size, wait: r.wait, refused: refusedDAV,
		prepare: func(req *http.Request) {
			req.SetBasicAuth(d.target.Username, d.target.Secret)
			if r.method == http.MethodPut {
				// Who refuses a file says so before it is sent, not by hanging up.
				req.Header.Set("Expect", "100-continue")
			}
			for name, value := range r.header {
				req.Header.Set(name, value)
			}
		},
	})
}

// ask is do for a request whose answer has nothing to read.
func (d *dav) ask(ctx context.Context, r davRequest) error {
	resp, err := d.do(ctx, r)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// refusedDAV reads why data is no success, as a Nextcloud says it.
func refusedDAV(status int, data []byte) refusal {
	var why struct {
		Message string `xml:"http://sabredav.org/ns message"`
	}
	_ = xml.Unmarshal(data, &why)
	return refusal{status: status, Message: why.Message}
}

func hasStatus(err error, status int) bool {
	r, ok := errors.AsType[refusal](err)
	return ok && r.status == status
}

// whether is err, unless that comes of the target's folder not being there: it may
// be on a disk that isn't mounted, and then no copy is gone.
func (d *dav) whether(ctx context.Context, err error) error {
	if !hasStatus(err, http.StatusNotFound) && !hasStatus(err, http.StatusConflict) {
		return err
	}
	if _, there := d.properties(ctx, d.target.Address, "0"); hasStatus(there, http.StatusNotFound) {
		return fmt.Errorf("the storage has no folder %s", d.target.Address)
	}
	return err
}

func (d *dav) put(ctx context.Context, name string, r io.Reader, size int64) error {
	if err := d.makeFolders(ctx, name); err != nil {
		return d.whether(ctx, err)
	}
	if d.uploads == "" {
		return d.whether(ctx, d.putWhole(ctx, name, r, size))
	}
	part := make([]byte, min(size, partSizeOf(size, d.part)))
	if size > int64(len(part)) {
		return d.putChunks(ctx, name, r, size, part)
	}
	if _, err := io.ReadFull(r, part); err != nil {
		return err
	}
	return d.whether(ctx, d.ask(ctx, davRequest{method: http.MethodPut, address: d.address(name), body: part}))
}

// makeFolders makes the folders that name is in, within the target's.
func (d *dav) makeFolders(ctx context.Context, name string) error {
	for i, c := range name {
		if c != '/' {
			continue
		}
		if err := d.makeFolder(ctx, davRequest{address: d.address(name[:i])}); err != nil {
			return err
		}
	}
	return nil
}

// makeFolder makes the folder at r's address. That it is there is no error.
func (d *dav) makeFolder(ctx context.Context, r davRequest) error {
	r.method = "MKCOL"
	if err := d.ask(ctx, r); !hasStatus(err, http.StatusMethodNotAllowed) {
		return err
	}
	return nil
}

// putWhole stores a file in one request, whose body is gone if that fails, and
// under another name until all of it is there: a server may keep half a file.
func (d *dav) putWhole(ctx context.Context, name string, r io.Reader, size int64) error {
	from := &source{r: r}
	resp, err := d.once(ctx, davRequest{method: http.MethodPut, address: d.address(name + unfinished)}, from, size)
	if err == nil {
		err = resp.Body.Close()
	}
	if from.err != nil {
		err = from.err // whatever the server or net/http made of that
	}
	if err == nil {
		err = d.ask(ctx, davRequest{method: "MOVE", address: d.address(name + unfinished), header: map[string]string{"Destination": d.address(name), "Overwrite": "T"}})
	}
	if err != nil {
		last, cancel := lastWords(ctx)
		defer cancel()
		_ = d.delete(last, name+unfinished) // clean does it otherwise
	}
	return err
}

// source remembers why r can't be read.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

// upload is a file that a Nextcloud gets in chunks. They are a folder until the
// last step makes them the file.
type upload struct {
	folder string // its address
	header map[string]string
}

// begin begins to send the file name.
func (d *dav) begin(ctx context.Context, name string) (upload, error) {
	u := upload{folder: d.uploads + "/cblstk-" + rand.Text(), header: map[string]string{"Destination": d.address(name)}}
	return u, d.makeFolder(ctx, davRequest{address: u.folder, header: u.header})
}

// putChunks stores a file in chunks, each read into part.
func (d *dav) putChunks(ctx context.Context, name string, r io.Reader, size int64, part []byte) error {
	u, err := d.begin(ctx, name)
	if err == nil {
		u.header["OC-Total-Length"] = strconv.FormatInt(size, 10)
		err = d.sendChunks(ctx, u, r, size, part)
	}
	if err == nil {
		err = d.assemble(ctx, u, name, size)
	}
	if err != nil {
		last, cancel := lastWords(ctx)
		defer cancel()
		_ = d.remove(last, u.folder) // Nextcloud does it otherwise, a day later
	}
	return err
}

func (d *dav) sendChunks(ctx context.Context, u upload, r io.Reader, size int64, part []byte) error {
	for number := 1; size > 0; number++ {
		part = part[:min(size, int64(len(part)))]
		if _, err := io.ReadFull(r, part); err != nil {
			return err
		}
		size -= int64(len(part))
		if err := d.ask(ctx, davRequest{method: http.MethodPut, address: fmt.Sprintf("%s/%05d", u.folder, number), header: u.header, body: part}); err != nil {
			return err
		}
	}
	return nil
}

// assemble makes the file name of u's chunks. That can take minutes, and a proxy
// in front of the Nextcloud may not wait for it. So it isn't asked for again, but
// looked for.
func (d *dav) assemble(ctx context.Context, u upload, name string, size int64) error {
	limited, cancel := context.WithTimeout(ctx, assembling)
	defer cancel()
	resp, err := d.once(ctx, davRequest{method: "MOVE", address: u.folder + "/.file", header: u.header, wait: assembling}, nil, 0)
	if err == nil {
		return resp.Body.Close()
	}
	for mayGoOn(err) {
		if files, asked := d.properties(ctx, d.address(name), "0"); asked == nil && len(files) == 1 && files[0].size == size {
			return nil
		}
		select {
		case <-limited.Done():
			return err
		case <-time.After(retryWait):
		}
	}
	return err
}

// mayGoOn is whether a server may still be at a request that ended with err: a
// proxy gave up, or the connection broke. Cloudflare has numbers of its own.
func mayGoOn(err error) bool {
	r, ok := errors.AsType[refusal](err)
	return !ok || r.status == http.StatusBadGateway || r.status == http.StatusGatewayTimeout || r.status >= 520
}

func (d *dav) get(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := d.do(ctx, davRequest{method: http.MethodGet, address: d.address(name)})
	if err = d.whether(ctx, err); hasStatus(err, http.StatusNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (d *dav) delete(ctx context.Context, name string) error { return d.remove(ctx, d.address(name)) }

// remove removes what is at address. That there is nothing is no error.
func (d *dav) remove(ctx context.Context, address string) error {
	err := d.whether(ctx, d.ask(ctx, davRequest{method: http.MethodDelete, address: address}))
	if hasStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

func (d *dav) list(ctx context.Context, prefix string) ([]File, error) {
	all, err := d.walk(ctx, prefix)
	whole, _ := split(all)
	return whole, err
}

// clean has nothing to do at a Nextcloud. That doesn't say which uploads there
// are, and deletes those that nothing was sent to for a day.
func (d *dav) clean(ctx context.Context, prefix string) error {
	if d.uploads != "" {
		return nil
	}
	all, err := d.walk(ctx, prefix)
	if err != nil {
		return err
	}
	_, parts := split(all)
	for _, f := range parts {
		if err := d.delete(ctx, f.Name); err != nil {
			return err
		}
	}
	return nil
}

func (d *dav) walk(ctx context.Context, prefix string) ([]File, error) {
	return walk(prefix, func(folder string) ([]entry, error) { return d.in(ctx, d.address(folder)) })
}

// in returns what is in the folder at address: nothing if there is none.
func (d *dav) in(ctx context.Context, address string) ([]entry, error) {
	all, err := d.properties(ctx, address, "1")
	if err = d.whether(ctx, err); hasStatus(err, http.StatusNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, withoutAddress(err)
	}
	var in []entry
	for _, e := range all { // the folder itself is one of them
		if name, ok := strings.CutPrefix(e.name, path.Clean("/"+u.Path)+"/"); ok && !strings.Contains(name, "/") {
			e.name = name
			in = append(in, e)
		}
	}
	return in, nil
}

// properties returns what is at address, and with a depth of 1 also what is in
// it. The names are whole paths on the server.
func (d *dav) properties(ctx context.Context, address, depth string) ([]entry, error) {
	resp, err := d.do(ctx, davRequest{
		method: "PROPFIND", address: address, header: map[string]string{"Depth": depth, "Content-Type": "application/xml"},
		body: []byte(`<?xml version="1.0"?><propfind xmlns="DAV:"><prop><resourcetype/><getcontentlength/></prop></propfind>`),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		XMLName  xml.Name `xml:"DAV: multistatus"`
		Response []struct {
			Href     string `xml:"DAV: href"`
			Propstat []struct {
				Prop struct {
					Type struct {
						Collection *struct{} `xml:"DAV: collection"`
					} `xml:"DAV: resourcetype"`
					Size int64 `xml:"DAV: getcontentlength"`
				} `xml:"DAV: prop"`
			} `xml:"DAV: propstat"`
		} `xml:"DAV: response"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&answer); err != nil {
		return nil, fmt.Errorf("the storage's list can't be read: %w", err)
	}
	var all []entry
	for _, r := range answer.Response {
		u, err := url.Parse(r.Href)
		if err != nil {
			continue
		}
		e := entry{name: path.Clean("/" + u.Path)}
		for _, p := range r.Propstat { // one for what it has, and one for what it hasn't
			e.size = max(e.size, p.Prop.Size)
			e.folder = e.folder || p.Prop.Type.Collection != nil
		}
		all = append(all, e)
	}
	return all, nil
}
