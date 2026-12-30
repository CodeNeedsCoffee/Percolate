// Package openlibrary looks a book up on openlibrary.org, one request at a time and only when
// someone asks. Their rules: https://openlibrary.org/developers/api
package openlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Address is where new clients look. Tests point it elsewhere.
var Address = "https://openlibrary.org"

// Covers is where pictures come from. Tests point it elsewhere.
var Covers = "https://covers.openlibrary.org"

// Book is one possible match.
type Book struct {
	Source      string   `json:"source"`
	ID          string   `json:"id,omitempty"`
	Title       string   `json:"title"`
	Subtitle    string   `json:"subtitle,omitempty"`
	Authors     []string `json:"authors,omitempty"`
	Year        int      `json:"year,omitempty"`
	ISBN        string   `json:"isbn,omitempty"`
	Cover       string   `json:"cover_url,omitempty"`
	CoverID     int64    `json:"cover_id,omitempty"` // for asking this server for the picture instead
	Pages       int      `json:"pages,omitempty"`    // typical of its printed editions
	Description string   `json:"description,omitempty"`
}

// Client is safe for use by many requests.
type Client struct {
	Base string // for tests
	HTTP *http.Client
	// Agent names the program to Open Library. With a way to reach the host in it they allow
	// three requests a second, without one, one.
	Agent string
	gap   time.Duration

	mu    sync.Mutex
	next  time.Time
	cache map[string]cached
}

type cached struct {
	body []byte
	at   time.Time
}

// New makes a client. contact is optional.
func New(version, contact string) *Client {
	c := &Client{Base: Address, HTTP: &http.Client{Timeout: 15 * time.Second},
		Agent: "Percolate/" + version, gap: 1100 * time.Millisecond}
	if contact != "" {
		c.Agent += " (" + contact + ")"
		c.gap = 350 * time.Millisecond
	}
	return c
}

var errBusy = errors.New("too many lookups at once; try again shortly")

// Busy says whether the error is only that lookups are queued up.
func Busy(err error) bool { return errors.Is(err, errBusy) }

func (c *Client) get(ctx context.Context, path string, into any) error {
	c.mu.Lock()
	if v, ok := c.cache[path]; ok && time.Since(v.at) < 24*time.Hour {
		c.mu.Unlock()
		return json.Unmarshal(v.body, into)
	}
	now := time.Now()
	wait := c.next.Sub(now)
	if wait > 5*time.Second {
		c.mu.Unlock()
		return errBusy
	}
	c.next = now.Add(max(wait, 0) + c.gap)
	c.mu.Unlock()
	select {
	case <-time.After(max(wait, 0)):
	case <-ctx.Done():
		return ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.Agent)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Open Library: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil || res.StatusCode != http.StatusOK {
		return fmt.Errorf("Open Library answered %d", res.StatusCode)
	}
	c.mu.Lock()
	if c.cache == nil || len(c.cache) > 500 {
		c.cache = map[string]cached{}
	}
	c.cache[path] = cached{body, time.Now()}
	c.mu.Unlock()
	return json.Unmarshal(body, into)
}

var isbnPattern = regexp.MustCompile(`^([0-9]{9}[0-9X]|[0-9]{13})$`)

// ISBN tidies a number, or returns "" if it isn't one.
func ISBN(s string) string {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
	if !isbnPattern.MatchString(s) {
		return ""
	}
	return s
}

// Search looks by ISBN if there is one, otherwise by title and author.
func (c *Client) Search(ctx context.Context, isbn, title, author string) ([]Book, error) {
	q := url.Values{"limit": {"5"}, "fields": {"key,title,subtitle,author_name,first_publish_year,isbn,cover_i,number_of_pages_median"}}
	if isbn = ISBN(isbn); isbn != "" {
		q.Set("isbn", isbn)
	} else {
		q.Set("title", title)
		if author != "" {
			q.Set("author", author)
		}
	}
	var res struct {
		Docs []struct {
			Key      string   `json:"key"`
			Title    string   `json:"title"`
			Subtitle string   `json:"subtitle"`
			Authors  []string `json:"author_name"`
			Year     int      `json:"first_publish_year"`
			ISBN     []string `json:"isbn"`
			Cover    int64    `json:"cover_i"`
			Pages    int      `json:"number_of_pages_median"`
		} `json:"docs"`
	}
	if err := c.get(ctx, "/search.json?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	books := []Book{}
	for _, d := range res.Docs {
		b := Book{Source: "openlibrary", ID: strings.TrimPrefix(d.Key, "/works/"), Title: d.Title,
			Subtitle: d.Subtitle, Authors: d.Authors, Year: d.Year, ISBN: isbn, Pages: d.Pages}
		for _, n := range d.ISBN {
			if b.ISBN == "" && len(n) == 13 {
				b.ISBN = ISBN(n)
			}
		}
		if d.Cover > 0 {
			b.CoverID = d.Cover
			b.Cover = "https://covers.openlibrary.org/b/id/" + strconv.FormatInt(d.Cover, 10) + "-L.jpg"
		}
		books = append(books, b)
	}
	return books, nil
}

// Picture fetches a cover by its number: size M to look at, L to keep. Asking for covers by number
// isn't rationed, so it doesn't wait its turn. The caller checks that it really is a picture.
func (c *Client) Picture(ctx context.Context, id int64, size string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		Covers+"/b/id/"+strconv.FormatInt(id, 10)+"-"+size+".jpg?default=false", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.Agent)
	pictures := http.Client{Timeout: c.HTTP.Timeout, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		// they keep most covers at the Internet Archive, and nowhere else
		if len(via) > 5 || !theirs(r.URL.Hostname()) {
			return errors.New("a cover led somewhere unexpected")
		}
		return nil
	}}
	res, err := pictures.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach Open Library: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Open Library answered %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("the cover is too big")
	}
	return data, nil
}

func theirs(host string) bool {
	return host == "archive.org" || strings.HasSuffix(host, ".archive.org") || strings.HasSuffix(host, ".openlibrary.org")
}

var workID = regexp.MustCompile(`^OL[0-9]+W$`)

// IsWork says whether s is an Open Library work id.
func IsWork(s string) bool { return workID.MatchString(s) }

// Description fetches the longer text for one work.
func (c *Client) Description(ctx context.Context, id string) (string, error) {
	if !IsWork(id) {
		return "", errors.New("not an Open Library work")
	}
	var res struct {
		Description any `json:"description"`
	}
	if err := c.get(ctx, "/works/"+id+".json", &res); err != nil {
		return "", err
	}
	switch d := res.Description.(type) {
	case string:
		return d, nil
	case map[string]any:
		s, _ := d["value"].(string)
		return s, nil
	}
	return "", nil
}
