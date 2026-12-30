package refill

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func TestCoverOK(t *testing.T) {
	for address, want := range map[string]bool{
		"https://is1-ssl.mzstatic.com/image/x/600x600bb.jpg": true,
		"https://covers.openlibrary.org/b/id/1-L.jpg":        true,
		"http://covers.openlibrary.org/b/id/1-L.jpg":         false,
		"https://covers.openlibrary.org:8443/x":              false,
		"https://covers.openlibrary.org@evil.example/x":      false,
		"https://evilmzstatic.com/x":                         false,
		"https://localhost/x":                                false,
		"":                                                   false,
	} {
		if CoverOK(address) != want {
			t.Errorf("%q: want %v", address, want)
		}
	}
}

func TestGet(t *testing.T) {
	secret := strings.Repeat("s", 32)
	var moved bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			moved = true
		}
		var c jwt.RegisteredClaims
		_, err := jwt.ParseWithClaims(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), &c,
			func(*jwt.Token) (any, error) { return []byte(secret), nil },
			jwt.WithAudience("refill-books"), jwt.WithIssuer("percolate"), jwt.WithExpirationRequired())
		if err != nil || c.Subject != "" || c.IssuedAt == nil {
			t.Errorf("pass: %v %+v", err, c)
		}
		switch r.URL.Path {
		case "/api/v1/page":
			_, _ = w.Write([]byte("<html>"))
		case "/api/v1/moved":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"gone"}`))
		}
	}))
	defer srv.Close()
	if status, body, err := Get(context.Background(), srv.URL, secret, "/x"); err != nil || status != 404 || !strings.Contains(string(body), "gone") {
		t.Fatal(status, string(body), err)
	}
	if _, _, err := Get(context.Background(), srv.URL, secret, "/page"); err == nil {
		t.Fatal("a web page passed for an answer")
	}
	if _, _, err := Get(context.Background(), srv.URL, secret, "/moved"); err == nil || moved {
		t.Fatal("the pass followed a redirect")
	}
}
