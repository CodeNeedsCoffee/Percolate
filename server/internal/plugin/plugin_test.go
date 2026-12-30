package plugin

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// the test program stands in for percolate's plugin-exec
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "plugin-exec" {
		log.Fatal(Enter(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func write(t *testing.T, folder, slug, script string) Plugin {
	t.Helper()
	dir := filepath.Join(folder, slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"T","kind":"metadata","exec":"run.sh"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := Load(folder, slug)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func runner() Runner { return Runner{Self: []string{os.Args[0], "plugin-exec"}} }

func TestRunHasNoSecrets(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://secret")
	folder := t.TempDir()
	p := write(t, folder, "echo", `read line; printf '{"got":%s,"db":"%s"}' "$line" "$DATABASE_URL"`)
	var out struct {
		Got struct{ Title string }
		DB  string
	}
	if err := runner().Run(context.Background(), p, map[string]string{"title": "x"}, &out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if out.Got.Title != "x" || out.DB != "" {
		t.Fatalf("%+v", out)
	}
}

func TestConfined(t *testing.T) {
	if !Confined() {
		t.Skip("this kernel has no Landlock")
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("hidden"), 0o600); err != nil {
		t.Fatal(err)
	}
	work, readable := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(readable, "f"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := write(t, t.TempDir(), "peek", `a=$(cat `+secret+` 2>/dev/null); b=$(cat `+readable+`/f); c=$(cat /proc/1/cmdline 2>/dev/null)
echo y > mine && w=$(cat mine)
(echo z > `+readable+`/new) 2>/dev/null
printf '{"a":"%s","b":"%s","c":"%s","w":"%s"}' "$a" "$b" "$c" "$w"`)
	out := map[string]string{}
	if err := (Runner{Self: []string{os.Args[0], "plugin-exec"}}).Run(context.Background(), p, nil, &out, work, readable); err != nil {
		t.Fatal(err)
	}
	if out["a"] != "" || out["c"] != "" || out["b"] != "ok" || out["w"] != "y" {
		t.Fatalf("%v", out)
	}
	if _, err := os.Stat(filepath.Join(readable, "new")); err == nil {
		t.Fatal("wrote where it may only read")
	}
}

func TestChangesAndBadFolders(t *testing.T) {
	folder := t.TempDir()
	before := write(t, folder, "a", "true")
	after := write(t, folder, "a", "false")
	if before.Digest == after.Digest {
		t.Fatal("a change went unnoticed")
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(folder, "a", "link")); err != nil {
		t.Fatal(err)
	}
	found, problems := Discover(folder)
	if len(found) != 0 || len(problems) != 1 {
		t.Fatalf("%v %v", found, problems)
	}
	if _, err := Load(folder, ".."); err == nil {
		t.Fatal("left the folder")
	}
}

func TestTooSlow(t *testing.T) {
	p := write(t, t.TempDir(), "slow", "sleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 200_000_000)
	defer cancel()
	if err := runner().Run(ctx, p, nil, nil, t.TempDir()); err == nil {
		t.Fatal("not stopped")
	}
}

func TestBrowseIsOnlySettings(t *testing.T) {
	folder := t.TempDir()
	dir := filepath.Join(folder, "refill")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("s", 32)
	for manifest, want := range map[string]bool{
		`{"name":"R","kind":"browse","url":"http://refill:8096/","secret":"` + secret + `"}`: true,
		`{"name":"R","kind":"browse","url":"http://refill:8096","secret":"short"}`:           false,
		`{"name":"R","kind":"browse","url":"file:///etc","secret":"` + secret + `"}`:         false,
		`{"name":"R","kind":"browse","secret":"` + secret + `"}`:                             false,
	} {
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := Load(folder, "refill")
		if (err == nil) != want {
			t.Errorf("%s: %v", manifest, err)
		}
		if want && (p.URL != "http://refill:8096" || p.Secret != secret) {
			t.Errorf("%+v", p)
		}
		if told, _ := json.Marshal(p); strings.Contains(string(told), secret) {
			t.Error("the secret is told")
		}
	}
}
