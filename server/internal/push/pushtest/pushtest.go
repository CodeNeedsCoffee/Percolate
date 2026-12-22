// Package pushtest is a stand-in for Google's two addresses, with a throwaway account.
package pushtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

// Fake records what was sent. A device token starting "gone" is refused as unregistered.
type Fake struct {
	URL, AccountFile string

	mu   sync.Mutex
	Sent []string
	Auth int
}

// Messages returns a copy of what arrived.
func (f *Fake) Messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Sent...)
}

// New starts one.
func New(t *testing.T) *Fake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/token" {
			_, err := jwt.Parse(r.FormValue("assertion"), func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
				jwt.WithValidMethods([]string{"RS256"}))
			if err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.Auth++
			_, _ = w.Write([]byte(`{"access_token":"at","expires_in":3600}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/projects/p1/messages:send" || r.Header.Get("Authorization") != "Bearer at" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if strings.Contains(string(body), `"token":"gone`) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.Sent = append(f.Sent, string(body))
	}))
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	account, _ := json.Marshal(map[string]string{"project_id": "p1", "client_email": "x@p1.test", "token_uri": srv.URL + "/token",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	f.AccountFile = filepath.Join(t.TempDir(), "account.json")
	if err := os.WriteFile(f.AccountFile, account, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}
