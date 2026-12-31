// Package plugin runs a host's add-ons as separate programs. A plugin is a folder holding
// plugin.json and the program it names. It is sent one JSON object and may answer with one.
package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Kinds of plugin and how long one run of each may take.
var Kinds = map[string]time.Duration{
	"metadata": 20 * time.Second,
	"notify":   30 * time.Second,
	"backup":   12 * time.Hour, // a first upload of a whole library is slow
	"import":   2 * time.Hour,
	Browse:     0, // never run
	Service:    0, // nor this
}

// Browse is the kind that is only an address and a secret: a Refill server to look for books at.
const Browse = "browse"

// Service is another program of the host's that asks this server for things. It is only a secret and
// the scopes it wants, which the root account grants by approving it.
const Service = "service"

// Wishes is the scope that lists every open wish, without who made it.
const Wishes = "wishes"

// Books is the scope that adds books to one account's, and fills wishes with them.
const Books = "books"

var scopes = []string{Wishes, Books}

// Plugin is one found in the plugin folder.
type Plugin struct {
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Digest string `json:"code_sha256"` // of every file in the folder
	dir    string
	exec   string

	// where a Browse plugin's server is, and what the two share
	URL    string `json:"-"`
	Secret string `json:"-"`

	// Scopes is what a Service plugin may ask for
	Scopes []string `json:"-"`
	// BooksTo is the account that the Books scope adds to, by its id or username
	BooksTo string `json:"-"`
}

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Discover lists the well-formed plugins in a folder, and says what is wrong with the others.
func Discover(folder string) (found []Plugin, problems []string) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, []string{err.Error()}
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := Load(folder, e.Name())
		if err != nil {
			problems = append(problems, e.Name()+": "+err.Error())
			continue
		}
		found = append(found, p)
	}
	return found, problems
}

// Load reads one plugin.
func Load(folder, slug string) (p Plugin, err error) {
	if !slugPattern.MatchString(slug) {
		return p, errors.New("the folder name may hold only a-z, 0-9 and -")
	}
	dir, err := filepath.Abs(filepath.Join(folder, slug))
	if err != nil {
		return p, err
	}
	var manifest struct {
		Name, Kind, Exec, URL, Secret string
		Scopes                        []string
		BooksTo                       string `json:"books_to"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return p, errors.New("there is no plugin.json")
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return p, errors.New("plugin.json can't be read")
	}
	if _, ok := Kinds[manifest.Kind]; !ok {
		return p, errors.New("kind must be backup, browse, import, metadata, notify or service")
	}
	if manifest.Kind == Browse {
		u, err := url.Parse(manifest.URL)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || len(manifest.Secret) < 32 {
			return p, errors.New("plugin.json needs a url, and a secret of at least 32 characters")
		}
		manifest.Exec = "plugin.json" // there is no program
	}
	if manifest.Kind == Service {
		if len(manifest.Secret) < 32 || len(manifest.Scopes) == 0 {
			return p, errors.New("plugin.json needs scopes, and a secret of at least 32 characters")
		}
		if slices.Contains(manifest.Scopes, Books) != (manifest.BooksTo != "") {
			return p, errors.New("plugin.json needs books_to, the account that gets the books, with the books scope and only then")
		}
		manifest.Exec = "plugin.json" // there is no program
	} else {
		manifest.Scopes, manifest.BooksTo = []string{}, ""
	}
	for _, s := range manifest.Scopes {
		if !slices.Contains(scopes, s) {
			return p, fmt.Errorf("there is no scope called %q", s)
		}
	}
	if manifest.Name == "" || len(manifest.Name) > 100 || !filepath.IsLocal(manifest.Exec) {
		return p, errors.New("plugin.json needs a name, and an exec naming a file in the folder")
	}
	digest, err := digest(dir)
	if err != nil {
		return p, err
	}
	return Plugin{Slug: slug, Name: manifest.Name, Kind: manifest.Kind, Digest: digest,
		dir: dir, exec: filepath.Join(dir, manifest.Exec),
		URL: strings.TrimRight(manifest.URL, "/"), Secret: manifest.Secret, Scopes: manifest.Scopes,
		BooksTo: manifest.BooksTo}, nil
}

// digest changes when any file in the folder does, so an approval covers exactly what was seen.
func digest(dir string) (string, error) {
	h := sha256.New()
	count, total := 0, int64(0)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return errors.New("links and special files aren't allowed in a plugin")
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		count++
		total += info.Size()
		if count > 2000 || total > 200<<20 {
			return errors.New("the plugin is too large")
		}
		rel, _ := filepath.Rel(dir, p)
		fmt.Fprintf(h, "%q %o %d\n", rel, info.Mode().Perm(), info.Size())
		_, err = io.Copy(h, f)
		return err
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

// Runner starts plugins.
type Runner struct {
	// Self is this program, which confines the plugin before starting it.
	Self []string
	// Hold, when set, is asked every so often: while it says yes the plugin is frozen. Time
	// spent frozen doesn't count against the plugin's limit.
	Hold func() bool
}

var holdEvery = 2 * time.Second

var errTooSlow = errors.New("took too long")

// watch freezes and thaws a plugin's process group, and ends it when it has had its time.
func (r Runner) watch(ctx context.Context, group int, limit time.Duration, stop context.CancelCauseFunc) {
	tick := time.NewTicker(min(holdEvery, limit))
	defer tick.Stop()
	held, last := false, time.Now()
	for {
		if hold := r.Hold != nil && r.Hold(); hold != held {
			held = hold
			signal := syscall.SIGCONT
			if hold {
				signal = syscall.SIGSTOP
			}
			_ = syscall.Kill(-group, signal)
		}
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if !held {
				limit -= now.Sub(last)
			}
			last = now
			if limit <= 0 {
				stop(errTooSlow)
				return
			}
		}
	}
}

const maxAnswer = 1 << 20

type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := maxAnswer - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// Run sends in to the plugin and decodes its answer into out, which may be nil. read lists
// folders beyond its own that it may read; work is the one folder it may write. On a kernel
// without Landlock neither limit holds: the plugin has the server's access to files.
func (r Runner) Run(ctx context.Context, p Plugin, in, out any, work string, read ...string) error {
	confine := "yes"
	if !Confined() {
		confine = "no"
	}
	input, err := json.Marshal(in)
	if err != nil {
		return err
	}
	work, err = filepath.Abs(work)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	args := append(append([]string{}, r.Self[1:]...), p.exec, work, confine, p.dir)
	cmd := exec.CommandContext(ctx, r.Self[0], append(args, read...)...)
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(input)
	var answer, complaints capped
	cmd.Stdout, cmd.Stderr = &answer, &complaints
	// its own group, so that stopping it stops everything it started
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	if err = cmd.Start(); err == nil {
		done := make(chan struct{})
		watching, unwatch := context.WithCancel(ctx)
		go func() {
			defer close(done)
			r.watch(watching, cmd.Process.Pid, Kinds[p.Kind], cancel)
		}()
		err = cmd.Wait()
		unwatch()
		<-done // no signal is sent once the group may be gone
	}
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // nothing is left running
	}
	if context.Cause(ctx) == errTooSlow {
		return fmt.Errorf("%s took too long", p.Slug)
	}
	if err != nil {
		said := strings.TrimSpace(complaints.String())
		if len(said) > 500 {
			said = said[len(said)-500:]
		}
		return fmt.Errorf("%s failed: %s", p.Slug, strings.TrimSpace(said+" "+err.Error()))
	}
	if out != nil && answer.Len() > 0 {
		if err := json.Unmarshal(answer.Bytes(), out); err != nil {
			return fmt.Errorf("%s gave an answer that can't be read", p.Slug)
		}
	}
	return nil
}
