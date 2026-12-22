// Package logring keeps the last warnings and errors in memory, for the admin page.
package logring

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const keep = 200

// Line is one logged warning or error.
type Line struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

type store struct {
	mu    sync.Mutex
	lines []Line
}

var recent store

// Handler passes everything on to next and remembers warnings and errors.
type Handler struct{ slog.Handler }

// Handle implements slog.Handler.
func (h Handler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		var text strings.Builder
		text.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool {
			text.WriteString(" " + a.Key + "=" + a.Value.String())
			return true
		})
		recent.mu.Lock()
		recent.lines = append(recent.lines, Line{r.Time, r.Level.String(), text.String()})
		if len(recent.lines) > keep {
			recent.lines = recent.lines[len(recent.lines)-keep:]
		}
		recent.mu.Unlock()
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs keeps the wrapping.
func (h Handler) WithAttrs(a []slog.Attr) slog.Handler { return Handler{h.Handler.WithAttrs(a)} }

// WithGroup keeps the wrapping.
func (h Handler) WithGroup(n string) slog.Handler { return Handler{h.Handler.WithGroup(n)} }

// Recent returns the remembered lines, newest first.
func Recent() []Line {
	recent.mu.Lock()
	defer recent.mu.Unlock()
	out := make([]Line, 0, len(recent.lines))
	for i := len(recent.lines) - 1; i >= 0; i-- {
		out = append(out, recent.lines[i])
	}
	return out
}
