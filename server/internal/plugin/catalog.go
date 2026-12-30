package plugin

// A catalog is a list of plugins a host can install from the admin page, as Jellyfin does with
// plugin repositories. The host chooses whose list to trust in the server's settings.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Entry is one plugin a catalog offers, as a zip holding plugin.json and its files.
type Entry struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Version     string `json:"version"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"` // of the zip
}

const (
	maxList     = 1 << 20
	maxZip      = 50 << 20
	maxUnpacked = 200 << 20
	maxFiles    = 2000
)

var fetcher = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if r.URL.Scheme != "https" || len(via) > 5 {
		return errors.New("the catalog redirected somewhere that isn't https")
	}
	return nil
}}

func fetch(ctx context.Context, address string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(address, "https://") {
		return nil, errors.New("catalogs and plugins must be https addresses")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("that address can't be used")
	}
	res, err := fetcher.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download answered %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(body)) > limit {
		err = errors.New("the download is too large")
	}
	return body, err
}

// Catalog reads a list of plugins, leaving out entries that couldn't be installed.
func Catalog(ctx context.Context, address string) ([]Entry, error) {
	raw, err := fetch(ctx, address, maxList)
	if err != nil {
		return nil, err
	}
	var all []Entry
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, errors.New("the catalog can't be read")
	}
	out := []Entry{}
	for _, e := range all {
		// one that is only a server's address and secret is written by the host
		if _, ok := Kinds[e.Kind]; ok && e.Kind != Browse && slugPattern.MatchString(e.Slug) && len(e.SHA256) == 64 && strings.HasPrefix(e.URL, "https://") {
			out = append(out, e)
		}
	}
	return out, nil
}

// Install downloads an entry and puts it in the plugin folder, replacing an older copy. It does
// not approve it.
func Install(ctx context.Context, folder string, e Entry) error {
	raw, err := fetch(ctx, e.URL, maxZip)
	if err != nil {
		return err
	}
	return unpack(folder, e, raw)
}

func unpack(folder string, e Entry, raw []byte) error {
	if !slugPattern.MatchString(e.Slug) {
		return errors.New("that plugin has no usable name")
	}
	sum := sha256.Sum256(raw)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), e.SHA256) {
		return errors.New("the download doesn't match the catalog's fingerprint")
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return errors.New("the download isn't a zip file")
	}
	if len(z.File) > maxFiles {
		return errors.New("the plugin has too many files")
	}
	// unpacked beside its final place, so a failed install leaves the old one working
	stage, err := os.MkdirTemp(folder, ".install-")
	if err != nil {
		return fmt.Errorf("the plugin folder can't be written: %w", err)
	}
	defer os.RemoveAll(stage)
	if err := os.Mkdir(filepath.Join(stage, e.Slug), 0o755); err != nil {
		return err
	}
	left := int64(maxUnpacked)
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !filepath.IsLocal(f.Name) || !f.Mode().IsRegular() {
			return errors.New("the zip holds a file that isn't allowed")
		}
		target := filepath.Join(stage, e.Slug, f.Name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if f.Mode()&0o111 != 0 {
			mode = 0o755
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			in.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(in, left+1))
		in.Close()
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
		if left -= n; left < 0 {
			return errors.New("the plugin is too large")
		}
	}
	got, err := Load(stage, e.Slug)
	if err != nil {
		return err
	}
	if got.Kind != e.Kind {
		return errors.New("the plugin isn't the kind the catalog says")
	}
	final := filepath.Join(folder, e.Slug)
	if err := os.RemoveAll(final); err != nil {
		return err
	}
	return os.Rename(filepath.Join(stage, e.Slug), final)
}
