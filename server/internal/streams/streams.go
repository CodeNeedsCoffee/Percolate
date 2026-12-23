// Package streams limits how many files are being streamed at once. At the limit, the same
// person's oldest stream stops first; someone with nothing playing is told to wait.
package streams

import (
	"context"
	"math"
	"slices"
	"sync"
	"time"
)

// A stream stays counted briefly after its last request, because players fetch in pieces.
const linger = 30 * time.Second

type key struct{ user, file string }

type entry struct {
	started, seen time.Time
	open          int
	bytes         int64
	cancels       map[*context.CancelFunc]struct{}
}

// Limiter tracks active streams.
type Limiter struct {
	max int
	now func() time.Time
	mu  sync.Mutex
	on  map[key]*entry
	// last is when anything was last asked for or sent
	last time.Time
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
	e.seen, l.last = now, now
	e.cancels[&cancel] = struct{}{}
	return ctx, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		cancel()
		delete(e.cancels, &cancel)
		e.open--
		e.seen = l.now()
		l.last = e.seen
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

// Sent counts bytes delivered to a stream.
func (l *Limiter) Sent(user, file string, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.on[key{user, file}]; e != nil {
		e.bytes += int64(n)
		e.seen = l.now()
		l.last = e.seen
	}
}

// IdleFor is how long it has been since any stream asked for or was sent something. A player
// that is paused, with its connection still open, counts as idle.
func (l *Limiter) IdleFor() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last.IsZero() {
		return time.Duration(math.MaxInt64)
	}
	return l.now().Sub(l.last)
}

// SetMax changes the limit; streams already playing carry on.
func (l *Limiter) SetMax(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.max = n
}

// Stream is one stream being counted. It deliberately says nothing about the book.
type Stream struct {
	User    string    `json:"user_id"`
	Started time.Time `json:"started_at"`
	Bytes   int64     `json:"bytes"`
}

// List returns the streams counted now, oldest first.
func (l *Limiter) List() []Stream {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Stream{}
	for k, e := range l.on {
		if e.open > 0 || l.now().Sub(e.seen) <= linger {
			out = append(out, Stream{k.user, e.started, e.bytes})
		}
	}
	slices.SortFunc(out, func(a, b Stream) int { return a.Started.Compare(b.Started) })
	return out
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
