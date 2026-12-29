package importer

import (
	"testing"
	"testing/fstest"
)

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

func TestScan(t *testing.T) {
	src := fstest.MapFS{
		"Audio/Ann/Saga/Book One/10.mp3":        file("j"),
		"Audio/Ann/Saga/Book One/2.mp3":         file("b"),
		"Audio/Ann/Saga/Book One/cover.jpg":     file("c"),
		"Audio/Ann/Saga/Book One/metadata.json": file(`{"title":"Book One","authors":["Ann A."],"series":["Saga #1"],"isbn":"9780000000001","chapters":[{"title":"1","start":0,"end":5}]}`),
		"Audio/Bo/Discs/CD 1/a.m4a":             file("a"),
		"Audio/Bo/Discs/CD 2/b.m4a":             file("b"),
		"Audio/loose.m4b":                       file("l"),
		"Audio/Di/Video Named/v.mp4":            file("v"),
		"Books/Cy/Title/t.pdf":                  file("p"),
		"Books/Cy/Title/t.epub":                 file("e"),
		"Books/Cy/Title/t.mobi":                 file("m"),
		"Books/Cy/Title/notes.nfo":              file("n"),
		"Audio/.hidden/x.mp3":                   file("x"),
	}
	items, err := Scan(src)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Item{}
	for _, it := range items {
		by[it.Details.Title] = it
	}
	if d := by["Video Named"]; len(d.Audio) != 1 {
		t.Fatalf("an mp4 is audio: %+v", d)
	}
	if len(items) != 5 {
		t.Fatalf("found %d: %v", len(items), by)
	}
	one := by["Book One"]
	if len(one.Audio) != 2 || one.Audio[0] != "Audio/Ann/Saga/Book One/2.mp3" || one.Cover == "" || one.Details.Authors[0] != "Ann A." {
		t.Fatalf("tracks or details: %+v", one)
	}
	if d := by["Discs"]; len(d.Audio) != 2 || d.Details.Authors[0] != "Bo" {
		t.Fatalf("disc folders: %+v", d)
	}
	if _, ok := by["loose"]; !ok {
		t.Fatal("loose file missed")
	}
	title := by["Title"]
	if len(title.Ebooks) != 3 || title.Ebooks[0] != "Books/Cy/Title/t.epub" {
		t.Fatalf("epub should come first: %v", title.Ebooks)
	}
	if name, n := SplitSeries("Saga #1.5"); name != "Saga" || *n != 1.5 {
		t.Fatal(name, n)
	}
	if name, n := SplitSeries("No Number"); name != "No Number" || n != nil {
		t.Fatal(name, n)
	}
}

func TestYear(t *testing.T) {
	for in, want := range map[string]int{"2025": 2025, " 1897 ": 1897, "": 0, "soon": 0, "0": 0, "20251": 0} {
		got := year(in)
		if (got == nil && want != 0) || (got != nil && *got != want) {
			t.Errorf("year(%q) = %v, want %d", in, got, want)
		}
	}
}
