package koreader

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"
)

func TestDigestSamples(t *testing.T) {
	data := make([]byte, 5000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	// offsets 0, 1024 and 4096; 16384 is past the end
	var want []byte
	want = append(want, data[0:1024]...)
	want = append(want, data[1024:2048]...)
	want = append(want, data[4096:]...)
	sum := md5.Sum(want)
	got, err := Digest(bytes.NewReader(data))
	if err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatalf("%s %v", got, err)
	}
}

func archive(t *testing.T, files map[string]string) *bytes.Reader {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b.Bytes())
}

func TestPlace(t *testing.T) {
	epub := archive(t, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf": `<package><manifest><item id="a" href="a.html"/><item id="b" href="b.html"/></manifest>` +
			`<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"O/a.html": strings.Repeat("a", 100),
		"O/b.html": strings.Repeat("b", 300),
	})
	for fraction, want := range map[float64]string{0: "/body/DocFragment[1]/body", 0.5: "/body/DocFragment[2]/body", 1: "/body/DocFragment[2]/body"} {
		if got, ok := Place(epub, epub.Size(), "application/epub+zip", fraction); !ok || got != want {
			t.Fatalf("%v: %q", fraction, got)
		}
	}
	comic := archive(t, map[string]string{"1.jpg": "x", "2.jpg": "x", "3.png": "x", "4.jpg": "x", "ComicInfo.xml": "x"})
	if got, ok := Place(comic, comic.Size(), "application/vnd.comicbook+zip", 0.5); !ok || got != "2" {
		t.Fatalf("comic: %q", got)
	}
	if _, ok := Place(comic, comic.Size(), "application/pdf", 0.5); ok {
		t.Fatal("PDF has no place")
	}
}
