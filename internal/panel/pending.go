package panel

import (
	"maps"
	"sync"
	"time"
)

// maxPending is how many requests a pending keeps. Past it the oldest goes, so
// that asking again and again, which needs no account, can't fill the memory
// nor keep anyone else from asking.
const maxPending = 1000

// pending keeps requests that wait for a browser's answer, each for one
// answer and until it expires. They are in memory only: a restart forgets
// them. The zero value is empty and ready. It is safe for concurrent use.
type pending[T any] struct {
	mu      sync.Mutex
	entries map[string]pendingEntry[T]
}

type pendingEntry[T any] struct {
	value   T
	expires time.Time
}

// put keeps value under key, a random text, until expires.
func (p *pending[T]) put(key string, value T, now, expires time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	maps.DeleteFunc(p.entries, func(_ string, e pendingEntry[T]) bool { return !now.Before(e.expires) })
	if len(p.entries) >= maxPending {
		delete(p.entries, p.oldest())
	}
	if p.entries == nil {
		p.entries = make(map[string]pendingEntry[T])
	}
	p.entries[key] = pendingEntry[T]{value: value, expires: expires}
}

// take returns what is kept under key and forgets it; false means there is
// nothing, or that it has expired.
func (p *pending[T]) take(key string, now time.Time) (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer delete(p.entries, key)
	return p.kept(key, now)
}

// get is take, but doesn't forget it.
func (p *pending[T]) get(key string, now time.Time) (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kept(key, now)
}

// kept is get. The caller holds the lock.
func (p *pending[T]) kept(key string, now time.Time) (T, bool) {
	e, ok := p.entries[key]
	if !ok || !now.Before(e.expires) {
		var none T
		return none, false
	}
	return e.value, true
}

// oldest is the key of the entry that expires first.
func (p *pending[T]) oldest() string {
	var oldest string
	for key, e := range p.entries {
		if oldest == "" || e.expires.Before(p.entries[oldest].expires) {
			oldest = key
		}
	}
	return oldest
}
