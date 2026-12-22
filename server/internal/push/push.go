// Package push sends notifications through Firebase Cloud Messaging.
package push

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const scope = "https://www.googleapis.com/auth/firebase.messaging"

// ErrGone means the device's token no longer works and should be forgotten.
var ErrGone = errors.New("that device is no longer registered")

// Client sends for one Firebase project.
type Client struct {
	Base string // for tests
	HTTP *http.Client

	project, email, tokenURL string
	key                      *rsa.PrivateKey

	mu      sync.Mutex
	token   string
	expires time.Time
}

// Open reads the service account file downloaded from the Firebase console.
func Open(path string) (*Client, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the Firebase service account file can't be read: %w", err)
	}
	var account struct {
		Project string `json:"project_id"`
		Email   string `json:"client_email"`
		Key     string `json:"private_key"`
		Token   string `json:"token_uri"`
	}
	// the errors here never quote the file, which holds a private key
	if json.Unmarshal(raw, &account) != nil || account.Project == "" || account.Email == "" || account.Token == "" {
		return nil, errors.New("that is not a Firebase service account file")
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(account.Key))
	if err != nil {
		return nil, errors.New("the key in the Firebase service account file can't be read")
	}
	return &Client{Base: "https://fcm.googleapis.com", HTTP: &http.Client{Timeout: 20 * time.Second},
		project: account.Project, email: account.Email, tokenURL: account.Token, key: key}, nil
}

func (c *Client) access(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Until(c.expires) > time.Minute {
		return c.token, nil
	}
	now := time.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": c.email, "scope": scope, "aud": c.tokenURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}).SignedString(c.key)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Token   string `json:"access_token"`
		Seconds int    `json:"expires_in"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&out) != nil || out.Token == "" {
		return "", fmt.Errorf("Google refused the Firebase sign-in (%d)", res.StatusCode)
	}
	c.token, c.expires = out.Token, now.Add(time.Duration(out.Seconds)*time.Second)
	return c.token, nil
}

// Message is one notification for one device.
type Message struct {
	Title, Body string
	Data        map[string]string
}

// Send delivers to a device token.
func (c *Client) Send(ctx context.Context, device string, m Message) error {
	access, err := c.access(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"message": map[string]any{
		"token": device, "notification": map[string]string{"title": m.Title, "body": m.Body}, "data": m.Data,
		// iPhones stay silent unless a sound is asked for
		"apns": map[string]any{"payload": map[string]any{"aps": map[string]string{"sound": "default"}}}}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/v1/projects/"+url.PathEscape(c.project)+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	reply, _ := io.ReadAll(io.LimitReader(res.Body, 1<<14))
	if res.StatusCode == http.StatusNotFound || bytes.Contains(reply, []byte(`"UNREGISTERED"`)) {
		return ErrGone
	}
	return fmt.Errorf("Firebase answered %d", res.StatusCode)
}
