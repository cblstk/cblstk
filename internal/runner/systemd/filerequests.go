package systemd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httputil"
	"os"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// The exchange after a file request. The helper answers with one line, "ok"
// and a size or "error" and a refusal's code, before any content goes
// either way: a refused upload is never sent. A list or a file follows its
// answer, of the size given. For a write or an update, the node then sends
// the content in HTTP chunks, so that one cut short is never taken for a
// whole one, and the helper answers once more. A refusal is an answer: the
// unit fails only when something else goes wrong.
const (
	answerOK     = "ok"
	answerError  = "error"
	answerFailed = "failed" // the code of an error that is no refusal

	// answerTimeout bounds the node's wait for an answer: removing a large
	// folder takes a while.
	answerTimeout = 10 * time.Minute
)

// refusals are the errors that cross files.sock, and the code of each.
var refusals = []struct {
	code string
	err  error
}{
	{"invalid-path", nodeapi.ErrInvalidFilePath},
	{"no-file", nodeapi.ErrNoFile},
	{"not-file", nodeapi.ErrNotFile},
	{"not-folder", nodeapi.ErrNotFolder},
	{"exists", nodeapi.ErrFileExists},
	{"changed", nodeapi.ErrFileChanged},
	{"too-big", nodeapi.ErrFileTooBig},
	{"no-space", nodeapi.ErrNoSpace},
	{"running", nodeapi.ErrRunning},
}

// answerLine is the answer for err, or for size without one. An err that is
// no refusal comes back as failure: the unit's journal says what it was.
func answerLine(size int64, err error) (line string, failure error) {
	if err == nil {
		return answerOK + " " + strconv.FormatInt(size, 10) + "\n", nil
	}
	for _, r := range refusals {
		if errors.Is(err, r.err) {
			return answerError + " " + r.code + "\n", nil
		}
	}
	return answerError + " " + answerFailed + "\n", err
}

// parseAnswer reads an answer line: a size, or why the helper refused.
func parseAnswer(line string) (size int64, refusal, err error) {
	word, arg, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
	switch word {
	case answerOK:
		if size, err := strconv.ParseUint(arg, 10, 63); err == nil {
			return int64(size), nil, nil
		}
	case answerError:
		for _, r := range refusals {
			if arg == r.code {
				return 0, r.err, nil
			}
		}
	}
	return 0, nil, fmt.Errorf("files: answer %q", line)
}

// serveFile does the file request that line holds in the world dir, and
// answers it on w: the helper's side. What a write or an update reads comes
// from r.
func serveFile(w io.Writer, r *bufio.Reader, line string, dir *os.Root) error {
	var req world.Request
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return fmt.Errorf("file request: %w", err)
	}
	answered := false
	answer := func(size int64, err error) error {
		line, failure := answerLine(size, err)
		_, err = io.WriteString(w, line)
		return errors.Join(failure, err)
	}
	open := func(size int64) (io.Writer, error) {
		answered = true
		return w, answer(size, nil)
	}
	content := &awaitedReader{ask: func() error { return answer(0, nil) }, r: httputil.NewChunkedReader(r)}
	err := world.Do(dir, req, content, open)
	if answered { // what it read is on its way: no room for another answer
		return err
	}
	return answer(0, err)
}

// awaitedReader reads from r once it has asked for it.
type awaitedReader struct {
	ask   func() error
	asked bool
	r     io.Reader
}

func (a *awaitedReader) Read(b []byte) (int, error) {
	if !a.asked {
		a.asked = true
		if err := a.ask(); err != nil {
			return 0, err
		}
	}
	return a.r.Read(b)
}

// requestFile has the files helper at the other end of conn do req, the
// node's side. A write or an update sends it content; a list or a read goes
// where open says.
func requestFile(conn *net.UnixConn, req world.Request, content io.Reader, open nodeapi.FileSink) (refusal, err error) {
	line, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(idleReader{conn, answerTimeout})
	if err := request(conn, r, fileRequest+string(line)+"\n"); err != nil {
		return nil, err
	}
	size, refusal, err := readAnswer(r)
	switch {
	case refusal != nil || err != nil:
		return refusal, err
	case req.Reads():
		return nil, receiveFile(r, size, open)
	case req.Writes():
		return sendFile(conn, r, content)
	}
	return nil, nil
}

func readAnswer(r *bufio.Reader) (size int64, refusal, err error) {
	line, err := readLine(r, maxFilesLine)
	if err != nil {
		return 0, nil, fmt.Errorf("files: answer: %w", err)
	}
	return parseAnswer(line)
}

func receiveFile(r io.Reader, size int64, open nodeapi.FileSink) error {
	out, err := open(size)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(out, r, size); err != nil {
		return fmt.Errorf("files: read: %w", err)
	}
	return nil
}

// sendFile sends content and reads the helper's last answer from r. When
// content fails, it ends without the last chunk, so the helper writes
// nothing.
func sendFile(conn net.Conn, r *bufio.Reader, content io.Reader) (refusal, err error) {
	source := &sourceReader{r: content}
	buf := bufio.NewWriterSize(deadlineWriter{conn, filesIdle}, 64<<10)
	chunks := httputil.NewChunkedWriter(buf)
	_, sendErr := io.Copy(chunks, source)
	if source.err != nil {
		return nil, fmt.Errorf("files: write: %w", source.err)
	}
	// If the helper stopped reading, its answer says why.
	sendErr = errors.Join(sendErr, chunks.Close(), buf.Flush())
	_, refusal, err = readAnswer(r)
	if refusal != nil {
		return refusal, nil
	}
	return nil, errors.Join(sendErr, err)
}

// sourceReader keeps the error, other than io.EOF, that reading r ended
// with: io.Copy does not say which side failed.
type sourceReader struct {
	r   io.Reader
	err error
}

func (s *sourceReader) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}
