package worker

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCopyWaitsForListeners(t *testing.T) {
	old := quietCheck
	quietCheck = time.Millisecond
	defer func() { quietCheck = old }()

	asked := 0
	w := &Worker{Listening: func() bool { asked++; return asked < 5 }}
	got, err := io.ReadAll(&yielding{context.Background(), w, strings.NewReader("book")})
	if err != nil || string(got) != "book" || asked < 5 {
		t.Fatal(string(got), err, asked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.Listening = func() bool { return true }
	if _, err := io.ReadAll(&yielding{ctx, w, strings.NewReader("book")}); err == nil {
		t.Fatal("a stopped server must not wait")
	}
}
