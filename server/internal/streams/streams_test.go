package streams

import (
	"context"
	"testing"
	"time"
)

func TestLimit(t *testing.T) {
	l := New(2)
	clock := time.Unix(0, 0)
	l.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	bg := context.Background()
	first, done1, ok1 := l.Start(bg, "a", "1")
	_, _, ok2 := l.Start(bg, "b", "1")
	if !ok1 || !ok2 {
		t.Fatal("under the limit was refused")
	}
	if _, _, ok := l.Start(bg, "c", "1"); ok {
		t.Fatal("a newcomer got past the limit")
	}
	if _, _, ok := l.Start(bg, "a", "1"); !ok {
		t.Fatal("a second request for the same file counts once")
	}
	if _, _, ok := l.Start(bg, "a", "2"); !ok {
		t.Fatal("the same person should replace their oldest")
	}
	if first.Err() == nil {
		t.Fatal("the oldest stream was not stopped")
	}
	done1()
}

func TestIdleStreamsExpire(t *testing.T) {
	l := New(1)
	clock := time.Unix(0, 0)
	l.now = func() time.Time { return clock }
	_, done, _ := l.Start(context.Background(), "a", "1")
	done()
	if _, _, ok := l.Start(context.Background(), "b", "1"); ok {
		t.Fatal("still counted just after finishing")
	}
	clock = clock.Add(linger + time.Second)
	if _, _, ok := l.Start(context.Background(), "b", "1"); !ok {
		t.Fatal("an idle stream was never released")
	}
}
