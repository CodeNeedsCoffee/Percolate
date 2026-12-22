package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"v1.2.0", "v1.1.9", true}, {"v1.2", "1.2.0", false}, {"v2.0.0", "v10.0.0", false},
		{"v1.3.0", "v1.2.0-4-gabcdef", true}, {"v1.0.0", "dev", false}, {"nightly", "v1.0.0", false},
	} {
		if Newer(c.latest, c.current) != c.want {
			t.Errorf("%s over %s", c.latest, c.current)
		}
	}
}

func TestCheck(t *testing.T) {
	released := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/a/b/releases/latest" || !released {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v9.0.0","html_url":"https://example.test/r"}`))
	}))
	defer srv.Close()
	c := New("a/b", "v1.0.0")
	c.Base = srv.URL
	if s, err := c.Check(context.Background()); err != nil || s.Latest != "" || s.Newer {
		t.Fatalf("%+v %v", s, err)
	}
	released = true
	c = New("a/b", "v1.0.0")
	c.Base = srv.URL
	if s, err := c.Check(context.Background()); err != nil || s.Latest != "v9.0.0" || !s.Newer {
		t.Fatalf("%+v %v", s, err)
	}
}
