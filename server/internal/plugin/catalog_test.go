package plugin

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestUnpack(t *testing.T) {
	folder := t.TempDir()
	entry := func(raw []byte) Entry {
		sum := sha256.Sum256(raw)
		return Entry{Slug: "hello", Kind: "notify", SHA256: hex.EncodeToString(sum[:])}
	}
	good := zipped(t, map[string]string{"plugin.json": `{"name":"Hello","kind":"notify","exec":"run.sh"}`, "run.sh": "#!/bin/sh\n"})
	if err := unpack(folder, entry(good), good); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(folder, "hello"); err != nil {
		t.Fatal(err)
	}
	wrong := entry(good)
	wrong.SHA256 = entry(nil).SHA256
	if unpack(folder, wrong, good) == nil {
		t.Error("a changed download was installed")
	}
	for _, name := range []string{"../escape", "/absolute"} {
		bad := zipped(t, map[string]string{name: "x"})
		if unpack(folder, entry(bad), bad) == nil {
			t.Errorf("%s was unpacked", name)
		}
	}
	// a failed update leaves the installed copy, and nothing else behind
	broken := zipped(t, map[string]string{"run.sh": "x"})
	if unpack(folder, entry(broken), broken) == nil {
		t.Error("a zip with no plugin.json was installed")
	}
	left, _ := os.ReadDir(folder)
	if len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(folder, "hello", "run.sh")); err != nil {
		t.Error(err)
	}
}
