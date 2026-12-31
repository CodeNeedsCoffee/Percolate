// Package auth checks Supabase sign-in tokens.
package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// User is who a request is from. Claims is passed to the database so its rules apply.
type User struct {
	ID     string
	AAL    string
	Claims string
	// AdminPage says the request came from the admin page, the one place a root account works.
	AdminPage bool
}

// Verifier accepts tokens from one Supabase project: ES256 keys published by the project,
// or the older shared secret.
type Verifier struct {
	issuer string
	secret []byte
	client *http.Client

	mu      sync.Mutex
	keys    map[string]*ecdsa.PublicKey
	fetched time.Time
}

// New makes a verifier. secret may be empty when the project signs with its own keys.
func New(supabaseURL, secret string) *Verifier {
	return &Verifier{
		issuer: strings.TrimRight(supabaseURL, "/") + "/auth/v1",
		secret: []byte(secret),
		client: &http.Client{Timeout: 10 * time.Second},
		keys:   map[string]*ecdsa.PublicKey{},
	}
}

var errInvalid = errors.New("invalid sign-in token")

// Verify checks the signature, issuer, audience and expiry.
func (v *Verifier) Verify(ctx context.Context, token string) (User, error) {
	claims := jwt.MapClaims{}
	methods := []string{"ES256"}
	if len(v.secret) > 0 {
		methods = append(methods, "HS256")
	}
	_, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() == "HS256" {
			return v.secret, nil
		}
		kid, _ := t.Header["kid"].(string)
		return v.key(ctx, kid)
	}, jwt.WithValidMethods(methods), jwt.WithIssuer(v.issuer), jwt.WithAudience("authenticated"), jwt.WithExpirationRequired())
	if err != nil {
		return User{}, fmt.Errorf("%w: %v", errInvalid, err)
	}
	sub, _ := claims["sub"].(string)
	role, _ := claims["role"].(string)
	if sub == "" || role != "authenticated" {
		return User{}, errInvalid
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return User{}, err
	}
	aal, _ := claims["aal"].(string)
	return User{ID: sub, AAL: aal, Claims: string(raw)}, nil
}

func (v *Verifier) key(ctx context.Context, kid string) (*ecdsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok && time.Since(v.fetched) < time.Hour {
		return k, nil
	}
	// don't let unknown key ids hammer the project
	if time.Since(v.fetched) > time.Minute {
		if err := v.fetch(ctx); err != nil {
			return nil, err
		}
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("unknown signing key")
}

func (v *Verifier) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.issuer+"/.well-known/jwks.json", nil)
	if err != nil {
		return err
	}
	res, err := v.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var set struct {
		Keys []struct{ Kid, Kty, Crv, X, Y string }
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&set) != nil {
		return errors.New("could not read the project's signing keys")
	}
	keys := map[string]*ecdsa.PublicKey{}
	for _, k := range set.Keys {
		x, errX := base64.RawURLEncoding.DecodeString(k.X)
		y, errY := base64.RawURLEncoding.DecodeString(k.Y)
		if k.Kty != "EC" || k.Crv != "P-256" || errX != nil || errY != nil {
			continue
		}
		keys[k.Kid] = &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
	}
	v.keys, v.fetched = keys, time.Now()
	return nil
}
