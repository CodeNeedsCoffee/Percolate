// Package accounts does the few things that need the project's service key: making a child's
// account, signing a paired device in, and removing a lost second factor. Without the key
// those features are off.
package accounts

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var errGone = errors.New("the sign-in service has no such account")

// ErrNoEmail means there is nowhere to send a sign-in code.
var ErrNoEmail = errors.New("this account has no email address")

// Admin talks to the project's sign-in service.
type Admin struct {
	base, key string
	client    *http.Client
}

// New returns nil when there is no service key.
func New(authURL, serviceKey string) *Admin {
	if serviceKey == "" {
		return nil
	}
	return &Admin{strings.TrimRight(authURL, "/"), serviceKey, &http.Client{Timeout: 15 * time.Second}}
}

func (a *Admin) do(ctx context.Context, method, path string, in, out any) error {
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	req.Header.Set("apikey", a.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return errGone
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("the sign-in service answered %d", res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// CreateChild makes an account that has no usable email; it is only entered by pairing.
func (a *Admin) CreateChild(ctx context.Context) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	var user struct{ ID string }
	err := a.do(ctx, http.MethodPost, "/admin/users",
		map[string]any{"email": "child-" + hex.EncodeToString(b) + "@children.invalid", "email_confirm": true}, &user)
	if err == nil && user.ID == "" {
		err = errors.New("no account was made")
	}
	return user.ID, err
}

// SignInToken returns a one-time token the app exchanges for a session.
func (a *Admin) SignInToken(ctx context.Context, user string) (string, error) {
	var u struct{ Email string }
	if err := a.do(ctx, http.MethodGet, "/admin/users/"+url.PathEscape(user), nil, &u); err != nil {
		return "", err
	}
	var link struct {
		Hash string `json:"hashed_token"`
	}
	err := a.do(ctx, http.MethodPost, "/admin/generate_link", map[string]any{"type": "magiclink", "email": u.Email}, &link)
	if err == nil && link.Hash == "" {
		err = errors.New("no sign-in token was made")
	}
	return link.Hash, err
}

// SendSignIn emails the member their own sign-in code. A child's account has no email.
func (a *Admin) SendSignIn(ctx context.Context, user string) error {
	var u struct{ Email string }
	if err := a.do(ctx, http.MethodGet, "/admin/users/"+url.PathEscape(user), nil, &u); err != nil {
		return err
	}
	if u.Email == "" || strings.HasSuffix(u.Email, "@children.invalid") {
		return ErrNoEmail
	}
	return a.do(ctx, http.MethodPost, "/otp", map[string]any{"email": u.Email, "create_user": false}, nil)
}

// Factors lists the ids of a user's second factors.
func (a *Admin) Factors(ctx context.Context, user string) ([]string, error) {
	var u struct {
		Factors []struct{ ID string }
	}
	if err := a.do(ctx, http.MethodGet, "/admin/users/"+url.PathEscape(user), nil, &u); err != nil {
		return nil, err
	}
	ids := make([]string, len(u.Factors))
	for i, f := range u.Factors {
		ids[i] = f.ID
	}
	return ids, nil
}

// RemoveFactors deletes the given second factors.
func (a *Admin) RemoveFactors(ctx context.Context, user string, ids []string) error {
	for _, id := range ids {
		if err := a.do(ctx, http.MethodDelete, "/admin/users/"+url.PathEscape(user)+"/factors/"+url.PathEscape(id), nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes a sign-in account, which takes the person's data with it. One that is already
// gone counts as done, so a deletion that stopped half way can be repeated.
func (a *Admin) Delete(ctx context.Context, user string) error {
	err := a.do(ctx, http.MethodDelete, "/admin/users/"+url.PathEscape(user), nil, nil)
	if errors.Is(err, errGone) {
		return nil
	}
	return err
}

// CreateMember makes an account for someone whose address is already known, as when moving in
// from another server. No email is sent: they sign in later with a code, Google or Apple.
func (a *Admin) CreateMember(ctx context.Context, email string) (string, error) {
	var user struct{ ID string }
	err := a.do(ctx, http.MethodPost, "/admin/users", map[string]any{"email": email, "email_confirm": true}, &user)
	if err == nil && user.ID == "" {
		err = errors.New("no account was made")
	}
	return user.ID, err
}
