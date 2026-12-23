package httpapi

import (
	"net/http/httptest"
	"testing"
)

func TestVisitor(t *testing.T) {
	for _, c := range []struct{ peer, header, want string }{
		{"10.89.0.1:5", "203.0.113.7", "203.0.113.7"},
		{"127.0.0.1:5", "", "127.0.0.1"},
		{"198.51.100.2:5", "203.0.113.7", "198.51.100.2"}, // a stranger's header says nothing
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.peer
		if c.header != "" {
			r.Header.Set("CF-Connecting-IP", c.header)
		}
		if got := visitor(r); got != c.want {
			t.Errorf("%s %q: %q", c.peer, c.header, got)
		}
	}
}
