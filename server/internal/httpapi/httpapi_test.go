package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
)

func get(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	h := New(config.Config{Name: "Home", SupabaseURL: "https://x.supabase.co", SupabaseAnonKey: "anon"}, nil, nil, nil, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return rec.Code, body
}

func TestPublicRoutes(t *testing.T) {
	if code, body := get(t, "/api/v1/health"); code != 200 || body["status"] != "ok" {
		t.Fatalf("health: %d %v", code, body)
	}
	if code, body := get(t, "/api/v1/server"); code != 200 || body["name"] != "Home" || body["api_version"] != float64(1) {
		t.Fatalf("server: %d %v", code, body)
	}
	if code, _ := get(t, "/api/v1/nothing"); code != 404 {
		t.Fatalf("unknown route: %d", code)
	}
}

func TestGoogleClientIDIsSaidOnlyWhenSet(t *testing.T) {
	for _, id := range []string{"", "123.apps.googleusercontent.com"} {
		rec := httptest.NewRecorder()
		New(config.Config{GoogleClientID: id}, nil, nil, nil, nil).
			ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/server", nil))
		if said := strings.Contains(rec.Body.String(), "google_client_id"); said != (id != "") {
			t.Fatalf("%q: %s", id, rec.Body)
		}
	}
}

func TestInvitePage(t *testing.T) {
	h := New(config.Config{}, nil, nil, nil, nil)
	for path, want := range map[string]string{"/invite": "Open in Steeped", "/invite.js": "steeped://app/percolate?server=", "/invite.css": ".button"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatalf("%s: no content policy", path)
		}
	}
}
