package auth

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func sign(t *testing.T, secret string, c jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerify(t *testing.T) {
	v := New("https://x.supabase.co/", "secret")
	good := func() jwt.MapClaims {
		return jwt.MapClaims{"iss": "https://x.supabase.co/auth/v1", "aud": "authenticated", "role": "authenticated",
			"sub": "u1", "aal": "aal2", "exp": time.Now().Add(time.Minute).Unix()}
	}
	u, err := v.Verify(context.Background(), sign(t, "secret", good()))
	if err != nil || u.ID != "u1" || u.AAL != "aal2" {
		t.Fatalf("good token: %+v %v", u, err)
	}
	for name, change := range map[string]func(jwt.MapClaims){
		"expired":      func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() },
		"no expiry":    func(c jwt.MapClaims) { delete(c, "exp") },
		"other issuer": func(c jwt.MapClaims) { c["iss"] = "https://evil/auth/v1" },
		"anon role":    func(c jwt.MapClaims) { c["role"] = "anon" },
		"service role": func(c jwt.MapClaims) { c["role"] = "service_role" },
		"audience":     func(c jwt.MapClaims) { c["aud"] = "other" },
	} {
		c := good()
		change(c)
		if _, err := v.Verify(context.Background(), sign(t, "secret", c)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := v.Verify(context.Background(), sign(t, "wrong", good())); err == nil {
		t.Error("wrong signature accepted")
	}
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, good()).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := v.Verify(context.Background(), none); err == nil {
		t.Error("unsigned token accepted")
	}
}
