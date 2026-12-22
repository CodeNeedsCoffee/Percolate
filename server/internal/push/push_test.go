package push_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/push"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/push/pushtest"
)

func TestSend(t *testing.T) {
	fake := pushtest.New(t)
	c, err := push.Open(fake.AccountFile)
	if err != nil {
		t.Fatal(err)
	}
	c.Base = fake.URL
	m := push.Message{Title: "Percolate", Body: "Hello", Data: map[string]string{"event": "x"}}
	for range 2 {
		if err := c.Send(context.Background(), "device1", m); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Send(context.Background(), "gone1", m); !errors.Is(err, push.ErrGone) {
		t.Fatalf("got %v", err)
	}
	if got := fake.Messages(); len(got) != 2 || fake.Auth != 1 || !strings.Contains(got[0], `"body":"Hello"`) {
		t.Fatalf("%d sends, %d sign-ins", len(got), fake.Auth)
	}
}

func TestBadAccountFile(t *testing.T) {
	path := t.TempDir() + "/a.json"
	_ = os.WriteFile(path, []byte(`{"private_key":"SECRET"`), 0o600)
	if _, err := push.Open(path); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("got %v", err)
	}
}
