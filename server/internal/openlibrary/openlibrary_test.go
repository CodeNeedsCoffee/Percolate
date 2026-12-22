package openlibrary

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchAndDescription(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("User-Agent") != "Percolate/1.2 (host@example.test)" {
			t.Errorf("agent %q", r.Header.Get("User-Agent"))
		}
		if r.URL.Path == "/works/OL1W.json" {
			_, _ = w.Write([]byte(`{"description":{"type":"/type/text","value":"A story."}}`))
			return
		}
		if r.URL.Query().Get("isbn") != "9780000000001" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"docs":[{"key":"/works/OL1W","title":"T","author_name":["A"],"cover_i":7}]}`))
	}))
	defer srv.Close()
	c := New("1.2", "host@example.test")
	c.Base = srv.URL
	for range 2 { // the second is answered from memory
		books, err := c.Search(context.Background(), "978-0-00-000000-1", "ignored", "")
		if err != nil || len(books) != 1 || books[0].ID != "OL1W" || books[0].ISBN != "9780000000001" || books[0].Cover == "" {
			t.Fatalf("%v %v", books, err)
		}
	}
	if d, err := c.Description(context.Background(), "OL1W"); err != nil || d != "A story." {
		t.Fatalf("%q %v", d, err)
	}
	if _, err := c.Description(context.Background(), "../x"); err == nil {
		t.Fatal("bad id accepted")
	}
	if calls != 2 {
		t.Fatalf("%d calls", calls)
	}
}
