package streams

import (
	"context"
	"testing"
	"time"
)

func TestIdleFor(t *testing.T) {
	l := New(2)
	clock := time.Unix(1000, 0)
	l.now = func() time.Time { return clock }
	if l.IdleFor() < time.Hour {
		t.Fatal("nothing has ever played")
	}
	_, done, _ := l.Start(context.Background(), "a", "1")
	clock = clock.Add(time.Minute)
	l.Sent("a", "1", 10)
	if l.IdleFor() != 0 {
		t.Fatal(l.IdleFor())
	}
	// still open but nothing moving, as when a player is paused
	clock = clock.Add(10 * time.Minute)
	if l.IdleFor() != 10*time.Minute {
		t.Fatal(l.IdleFor())
	}
	done()
	if l.IdleFor() != 0 {
		t.Fatal(l.IdleFor())
	}
}
