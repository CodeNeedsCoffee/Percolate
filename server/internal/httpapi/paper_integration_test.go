//go:build integration

package httpapi

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/openlibrary"
)

func TestPaperLookupAndCover(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 8, 12))); err != nil {
		t.Fatal(err)
	}
	ol := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search.json":
			_, _ = rw.Write([]byte(`{"docs":[{"key":"/works/OL9W","title":"Found","cover_i":7,"number_of_pages_median":320}]}`))
		case "/b/id/7-M.jpg", "/b/id/7-L.jpg":
			_, _ = rw.Write(picture.Bytes())
		case "/b/id/8-M.jpg", "/b/id/8-L.jpg":
			_, _ = rw.Write([]byte("<html>not a picture"))
		case "/b/id/9-M.jpg":
			http.Redirect(rw, r, "http://127.0.0.1:1/inside", http.StatusFound)
		default:
			http.NotFound(rw, r)
		}
	}))
	defer ol.Close()
	oldSearch, oldCovers := openlibrary.Address, openlibrary.Covers
	openlibrary.Address, openlibrary.Covers = ol.URL, ol.URL
	defer func() { openlibrary.Address, openlibrary.Covers = oldSearch, oldCovers }()

	w, _ := withServices(t, func(*config.Config) {})
	reader, other, child := id(610), id(611), id(612)
	w.person(reader, "paper_reader", false)
	w.person(other, "paper_other", false)
	w.person(child, "paper_child", false)
	w.exec(`insert into public.account_limits (user_id, guardian_id) values ($1, $2) on conflict do nothing`, child, reader)

	w.json("GET", "/api/v1/lookup", reader, nil, 400)
	w.json("GET", "/api/v1/lookup?isbn=12", reader, nil, 400)
	w.json("GET", "/api/v1/lookup?title=Found", child, nil, 403)
	w.json("GET", "/api/v1/lookup?title=Found", id(699), nil, 403) // signed in, but no member
	found := w.json("GET", "/api/v1/lookup?isbn=978-0-00-000000-2", reader, nil, 200)["results"].([]any)[0].(map[string]any)
	if found["pages"] != 320.0 || found["cover_id"] != 7.0 || found["isbn"] != "9780000000002" {
		t.Fatalf("%v", found)
	}

	code, head, data := w.call("GET", "/api/v1/lookup/covers/7", reader, nil, nil)
	if code != 200 || head.Get("Content-Type") != "image/png" || !bytes.Equal(data, picture.Bytes()) {
		t.Fatalf("cover: %d %v", code, head)
	}
	w.json("GET", "/api/v1/lookup/covers/7", child, nil, 403)
	w.json("GET", "/api/v1/lookup/covers/8", reader, nil, 404)
	w.json("GET", "/api/v1/lookup/covers/9", reader, nil, 502)
	w.json("GET", "/api/v1/lookup/covers/x", reader, nil, 404)

	paper, file := id(620), id(621)
	w.exec(`insert into public.books (id, owner_id, title, is_paper) values ($1, $2, 'Found', true)`, paper, reader)
	w.exec(`insert into public.books (id, owner_id, title) values ($1, $2, 'A file')`, file, reader)
	pick := map[string]any{"openlibrary_cover": 7}
	w.json("PUT", "/api/v1/books/"+paper+"/cover", other, pick, 404)
	w.json("PUT", "/api/v1/books/"+file+"/cover", reader, pick, 404)
	w.json("PUT", "/api/v1/books/"+paper+"/cover", reader, map[string]any{"openlibrary_cover": 8}, 400)
	w.json("PUT", "/api/v1/books/"+paper+"/cover", reader, pick, 200)
	if code, _, _ := w.call("GET", "/api/v1/books/"+paper+"/cover", reader, nil, nil); code != 200 {
		t.Fatalf("own cover: %d", code)
	}
	w.json("GET", "/api/v1/books/"+paper+"/cover", other, nil, 404)

	// on a shelf anyone may see, the cover shows; the book itself still doesn't
	list := id(622)
	w.exec(`insert into public.playlists (id, user_id, name, scope) values ($1, $2, 'Shelf', 'public')`, list, reader)
	w.exec(`insert into public.playlist_items (playlist_id, book_id, ordinal) values ($1, $2, 0)`, list, paper)
	if code, _, _ := w.call("GET", "/api/v1/books/"+paper+"/cover", other, nil, nil); code != 200 {
		t.Fatalf("cover on a shared shelf: %d", code)
	}
	w.json("GET", "/api/v1/books/"+paper+"/files", other, nil, 404)
	w.json("POST", "/api/v1/uploads", reader, map[string]any{"name": "a.epub", "size": 10, "book_id": paper}, 404)
}
