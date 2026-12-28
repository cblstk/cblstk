package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// What all kinds of storage have in common: a file is sent in parts, each of
// which is tried again if that may help, and nothing may hang.
const (
	partSize = 16 << 20 // bytes; a part is kept in memory, and more is sent in one of those at a time

	tries     = 3 // for each request
	retryWait = 5 * time.Second
	idle      = 2 * time.Minute // without a byte sent or received
)

// final is an error that another try doesn't help with.
type final struct{ error }

func (f final) Unwrap() error { return f.error }

var errTooMany error = final{errors.New("the storage has too many files")}

// idleError ends what nothing moved in for so long.
type idleError time.Duration

func (e idleError) Error() string {
	return fmt.Sprintf("the storage did nothing for %v", time.Duration(e))
}

// lastWords is a context to clean up in once ctx may have ended.
func lastWords(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

// again calls try until it works, a few times at most, and only as long as its
// error passes: another try may work.
func again(ctx context.Context, try func() error, passes func(error) bool) error {
	for left := tries - 1; ; left-- {
		err := try()
		if err == nil || left == 0 || !passes(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryWait):
		}
	}
}

// watcher ends a request in which nothing moves, however long all of it takes.
type watcher struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	wait   time.Duration
}

func watch(ctx context.Context, wait time.Duration) (context.Context, watcher) {
	limited, cancel := context.WithCancelCause(ctx)
	return limited, watcher{limited, cancel, time.AfterFunc(wait, func() { cancel(idleError(wait)) }), wait}
}

func (w watcher) moved() { w.timer.Reset(w.wait) }

func (w watcher) stop() {
	w.timer.Stop()
	w.cancel(nil)
}

// why is err, or what ended the request before it was stopped: an idleError, or the
// end of its context.
func (w watcher) why(err error) error {
	if cause := context.Cause(w.ctx); cause != nil {
		return cause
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
	b.w.moved()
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

// unfinished ends the name of a file until all of it is there, at storage that
// has no better way.
const unfinished = ".part"

// entry is a file or a folder in a folder.
type entry struct {
	name   string
	size   int64
	folder bool
}

// walk returns the files whose names begin with prefix, unfinished ones too. in
// returns what is in a folder: nothing if there is none, as for the first copy.
// It leaves out names that are far longer than any that a copy has.
func walk(prefix string, in func(folder string) ([]entry, error)) ([]File, error) {
	const (
		most    = 100_000 // files and folders to look at
		longest = 1024    // bytes of a name
	)
	var files []File
	seen := 0
	for folders := []string{prefix[:strings.LastIndexByte(prefix, '/')+1]}; len(folders) > 0; {
		folder := folders[0]
		folders = folders[1:]
		entries, err := in(folder)
		if err != nil {
			return nil, err
		}
		if seen += len(entries); seen > most {
			return nil, errTooMany
		}
		for _, e := range entries {
			name := folder + e.name
			switch {
			case !strings.HasPrefix(name, prefix) || len(name) > longest:
			case e.folder:
				folders = append(folders, name+"/")
			default:
				files = append(files, File{Name: name, Size: e.size})
			}
		}
	}
	return files, nil
}

// split returns those of files that are whole, and those that are not.
func split(files []File) (whole, parts []File) {
	for _, f := range files {
		if strings.HasSuffix(f.Name, unfinished) {
			parts = append(parts, f)
		} else {
			whole = append(whole, f)
		}
	}
	return whole, parts
}
