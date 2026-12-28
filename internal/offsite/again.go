package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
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

var (
	errIdle    = fmt.Errorf("the storage did nothing for %v", idle)
	errTooMany = errors.New("the storage has too many files")
)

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
}

func watch(ctx context.Context) (context.Context, watcher) {
	limited, cancel := context.WithCancelCause(ctx)
	return limited, watcher{limited, cancel, time.AfterFunc(idle, func() { cancel(errIdle) })}
}

func (w watcher) stop() {
	w.timer.Stop()
	w.cancel(nil)
}

// why is err, or what ended the request before it was stopped: errIdle, or the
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
