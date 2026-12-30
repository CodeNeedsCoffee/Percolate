// Package refill asks a Refill server about books that aren't here, for the wish list.
package refill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var client = &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse // the pass goes to the address the host wrote down, and no other
}}

const maxAnswer = 4 << 20

// Get asks the server at base for a path under /api/v1, and returns its status and JSON answer.
// The pass it shows is signed with the secret both servers have, and doesn't say who is asking.
func Get(ctx context.Context, base, secret, path string) (int, json.RawMessage, error) {
	now := time.Now()
	pass, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer: "percolate", Audience: jwt.ClaimStrings{"refill-books"},
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
	}).SignedString([]byte(secret))
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1"+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+pass)
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > maxAnswer || !json.Valid(body) {
		return 0, nil, fmt.Errorf("Refill answered %d with something unreadable", res.StatusCode)
	}
	return res.StatusCode, body, nil
}

// known says whether pictures may be fetched from a host: the ones Refill's covers come from.
func known(host string) bool {
	return host == "archive.org" || strings.HasSuffix(host, ".archive.org") || host == "covers.openlibrary.org" ||
		strings.HasSuffix(host, ".mzstatic.com")
}

// CoverOK says whether an address could be a cover. wishlist_items has the same rule.
func CoverOK(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && known(u.Host)
}

var pictures = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 5 || !known(r.URL.Hostname()) {
		return errors.New("a cover led somewhere unexpected")
	}
	return nil
}}

// Cover fetches a picture from an address CoverOK allows. The caller checks that it is one.
func Cover(ctx context.Context, address, agent string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", agent)
	res, err := pictures.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the cover's server answered %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("the cover is too big")
	}
	return data, err
}
