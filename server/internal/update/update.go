// Package update asks GitHub whether a newer release exists. It runs only when an admin asks.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status is what the admin is shown.
type Status struct {
	Current string    `json:"current"`
	Latest  string    `json:"latest,omitempty"` // empty when nothing has been released
	Newer   bool      `json:"newer"`
	URL     string    `json:"url,omitempty"`
	Checked time.Time `json:"checked_at"`
}

// Checker remembers the answer for six hours.
type Checker struct {
	Base, Repo, Current string
	HTTP                *http.Client

	mu   sync.Mutex
	last Status
}

// New checks the repository's releases.
func New(repo, current string) *Checker {
	return &Checker{Base: "https://api.github.com", Repo: repo, Current: current, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Check returns the latest release.
func (c *Checker) Check(ctx context.Context) (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.last.Checked) < 6*time.Hour {
		return c.last, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/repos/"+c.Repo+"/releases/latest", nil)
	if err != nil {
		return Status{}, err
	}
	req.Header.Set("User-Agent", "Percolate") // nothing about this server is sent
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return Status{}, fmt.Errorf("could not check for updates: %w", err)
	}
	defer res.Body.Close()
	s := Status{Current: c.Current, Checked: time.Now().UTC()}
	if res.StatusCode != http.StatusNotFound {
		var release struct {
			Tag string `json:"tag_name"`
			URL string `json:"html_url"`
		}
		if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&release) != nil {
			return Status{}, fmt.Errorf("could not check for updates: GitHub answered %d", res.StatusCode)
		}
		s.Latest, s.URL = release.Tag, release.URL
		s.Newer = Newer(release.Tag, c.Current)
	}
	c.last = s
	return s, nil
}

// Newer compares versions such as v1.4.2. A build without a number (such as "dev") is never
// told it is behind, since there is no telling.
func Newer(latest, current string) bool {
	a, okA := parts(latest)
	b, okB := parts(current)
	if !okA || !okB {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func parts(v string) (out [3]int, ok bool) {
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-") // drops git describe's suffix
	fields := strings.Split(v, ".")
	if len(fields) > 3 {
		return out, false
	}
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
