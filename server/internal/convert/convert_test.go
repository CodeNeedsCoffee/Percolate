package convert

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/convert/rartest"
)

func TestCBZ(t *testing.T) {
	rar := rartest.Build(
		rartest.File{Name: "Comic/001.jpg", Body: []byte("one")},
		rartest.File{Name: "Comic/002.PNG", Body: []byte("two")},
		rartest.File{Name: "../../evil.jpg", Body: []byte("e")},
		rartest.File{Name: "setup.exe", Body: []byte("no")},
		rartest.File{Name: "ComicInfo.xml", Body: []byte("<x/>")},
	)
	var out bytes.Buffer
	if err := CBZ(&out, bytes.NewReader(rar)); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, " ") != "Comic/001.jpg Comic/002.PNG evil.jpg ComicInfo.xml" {
		t.Fatalf("%v", names)
	}
	r, _ := z.File[1].Open()
	if body, _ := io.ReadAll(r); string(body) != "two" {
		t.Fatalf("%q", body)
	}
}

func TestRefuses(t *testing.T) {
	old := maxBytes
	maxBytes = 4
	defer func() { maxBytes = old }()
	for name, in := range map[string][]byte{
		"not a rar": []byte("PK\x03\x04 something else entirely"),
		"no pages":  rartest.Build(rartest.File{Name: "a.txt", Body: []byte("x")}),
		"too big":   rartest.Build(rartest.File{Name: "a.jpg", Body: []byte("123456")}),
		"truncated": rartest.Build(rartest.File{Name: "a.jpg", Body: []byte("1234")})[:40],
	} {
		if err := CBZ(io.Discard, bytes.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
