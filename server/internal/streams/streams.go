// Package streams limits how many files are being streamed at once. At the limit, the same
// person's oldest stream stops first; someone with nothing playing is told to wait.
package streams

import (
	"context"
	"sync"
	"time"
)

// A stream stays counted briefly after its last request, because players fetch in pieces.
const linger = 30 * time.Second

type key struct{ user, file string }

type entry struct {
	started, seen time.Time
	open          int
	cancels       map[*context.CancelFunc]struct{}
}

// Limiter tracks active streams.
type Limiter struct {
	max int
	now func() time.Time
	mu  sync.Mutex
	on  map[key]*entry
}

// New allows max streams at once.
func New(max int) *Limiter { return &Limiter{max: max, now: time.Now, on: map[key]*entry{}} }

// Start registers a request. ok is false when the server is full. The returned context ends if
// this stream is stopped to make room; call done when the request finishes.
func (l *Limiter) Start(ctx context.Context, user, file string) (context.Context, func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, e := range l.on {
		if e.open == 0 && now.Sub(e.seen) > linger {
			delete(l.on, k)
		}
	}
	k := key{user, file}
	e := l.on[k]
	if e == nil {
		if len(l.on) >= l.max && !l.evict(user) {
			return ctx, func() {}, false
		}
		e = &entry{started: now, cancels: map[*context.CancelFunc]struct{}{}}
		l.on[k] = e
	}
	ctx, cancel := context.WithCancel(ctx)
	e.open++
	e.seen = now
	e.cancels[&cancel] = struct{}{}
	return ctx, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		cancel()
		delete(e.cancels, &cancel)
		e.open--
		e.seen = l.now()
	}, true
}

func (l *Limiter) evict(user string) bool {
	var oldest key
	var found *entry
	for k, e := range l.on {
		if k.user == user && (found == nil || e.started.Before(found.started)) {
			oldest, found = k, e
		}
	}
	if found == nil {
		return false
	}
	for c := range found.cancels {
		(*c)()
	}
	delete(l.on, oldest)
	return true
}

// Active is how many streams are counted now, and the limit.
func (l *Limiter) Active() (int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.on {
		if e.open > 0 || l.now().Sub(e.seen) <= linger {
			n++
		}
	}
	return n, l.max
}
