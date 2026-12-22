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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Kinds of plugin and how long one run of each may take.
var Kinds = map[string]time.Duration{
	"metadata": 20 * time.Second,
	"notify":   30 * time.Second,
	"backup":   2 * time.Hour,
	"import":   2 * time.Hour,
}

// Plugin is one found in the plugin folder.
type Plugin struct {
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Digest string `json:"code_sha256"` // of every file in the folder
	dir    string
	exec   string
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
	var manifest struct{ Name, Kind, Exec string }
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return p, errors.New("there is no plugin.json")
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return p, errors.New("plugin.json can't be read")
	}
	if _, ok := Kinds[manifest.Kind]; !ok {
		return p, errors.New("kind must be backup, import, metadata or notify")
	}
	if manifest.Name == "" || len(manifest.Name) > 100 || !filepath.IsLocal(manifest.Exec) {
		return p, errors.New("plugin.json needs a name, and an exec naming a file in the folder")
	}
	digest, err := digest(dir)
	if err != nil {
		return p, err
	}
	return Plugin{Slug: slug, Name: manifest.Name, Kind: manifest.Kind, Digest: digest,
		dir: dir, exec: filepath.Join(dir, manifest.Exec)}, nil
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
	// Unconfined allows running on kernels without Landlock.
	Unconfined bool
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
// folders beyond its own that it may read; work is the one folder it may write.
func (r Runner) Run(ctx context.Context, p Plugin, in, out any, work string, read ...string) error {
	confine := "yes"
	if !Confined() {
		if !r.Unconfined {
			return errors.New("this kernel can't confine plugins; set PERCOLATE_PLUGINS_UNCONFINED=yes to run them anyway")
		}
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
	ctx, cancel := context.WithTimeout(ctx, Kinds[p.Kind])
	defer cancel()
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
	err = cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // nothing is left running
	}
	if ctx.Err() == context.DeadlineExceeded {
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
