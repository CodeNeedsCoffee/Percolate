// Package httpapi is the server's HTTP interface, described in api/openapi.yaml.
package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
)

// APIVersion changes only when older apps would break.
const APIVersion = 1

// Version is set at build time.
var Version = "dev"

// New returns the handler for every route.
func New(c config.Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	// what an app needs before anyone signs in; all of it is safe to publish
	mux.HandleFunc("GET /api/v1/server", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":              c.Name,
			"version":           Version,
			"api_version":       APIVersion,
			"supabase_url":      c.SupabaseURL,
			"supabase_anon_key": c.SupabaseAnonKey,
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	return headers(mux)
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
