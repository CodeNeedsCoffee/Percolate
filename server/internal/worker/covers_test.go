package worker

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const (
	png  = "\x89PNG\r\n\x1a\ncover"
	page = "\x89PNG\r\n\x1a\npage"
)

func zipped(t *testing.T, name string, files map[string]string) *os.File {
	f, err := os.Create(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	z := zip.NewWriter(f)
	for n, body := range files {
		w, _ := z.Create(n)
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestEmbeddedCover(t *testing.T) {
	ctx := context.Background()
	container := `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`
	for name, opf := range map[string]string{
		"epub3": `<package><manifest><item id="a" href="page.png" media-type="image/png"/>
			<item id="b" href="art%201.png" media-type="image/png" properties="cover-image"/></manifest></package>`,
		"epub2": `<package><metadata><meta name="cover" content="b"/></metadata><manifest>
			<item id="a" href="page.png" media-type="image/png"/><item id="b" href="art%201.png" media-type="image/png"/></manifest></package>`,
	} {
		f := zipped(t, "b.epub", map[string]string{"META-INF/container.xml": container, "OPS/book.opf": opf,
			"OPS/page.png": page, "OPS/art 1.png": png})
		if got := embeddedCover(ctx, f, "ebook", "b.epub"); string(got) != png {
			t.Errorf("%s: got %q", name, got)
		}
	}
	unnamed := zipped(t, "u.epub", map[string]string{"META-INF/container.xml": container, "OPS/page.png": page,
		"OPS/book.opf": `<package><manifest><item id="a" href="page.png" media-type="image/png"/></manifest></package>`})
	if got := embeddedCover(ctx, unnamed, "ebook", "u.epub"); got != nil {
		t.Errorf("guessed a cover: %q", got)
	}
	comic := zipped(t, "c.cbz", map[string]string{"002.png": page, "001.png": png, "notes.txt": "x"})
	if got := embeddedCover(ctx, comic, "ebook", "c.cbz"); string(got) != png {
		t.Errorf("comic: got %q", got)
	}
}

func TestAttachedPicture(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	art, book := filepath.Join(dir, "art.jpg"), filepath.Join(dir, "book.mp3")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "color=red:size=64x64", "-frames:v", "1", art},
		{"-f", "lavfi", "-i", "sine=duration=1", "-i", art, "-map", "0", "-map", "1", "-c:v", "copy", book},
	} {
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Skipf("can't make a sample: %s", out)
		}
	}
	f, err := os.Open(book)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := embeddedCover(context.Background(), f, "audio", "book.mp3")
	if !bytes.HasPrefix(got, []byte("\xff\xd8\xff")) {
		t.Fatalf("no picture: %d bytes", len(got))
	}
}
