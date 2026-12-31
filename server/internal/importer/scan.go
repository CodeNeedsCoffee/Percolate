// Package importer brings an Audiobookshelf library folder into Percolate. The source is only
// ever read.
package importer

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Chapter is one chapter of an audiobook, in seconds as Audiobookshelf stores them.
type Chapter struct {
	Title string  `json:"title"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// Details is what metadata.json holds, or what folder names suggest without it.
type Details struct {
	Title         string    `json:"title"`
	Subtitle      string    `json:"subtitle"`
	Authors       []string  `json:"authors"`
	Narrators     []string  `json:"narrators"`
	Series        []string  `json:"series"` // "Name #2"
	Description   string    `json:"description"`
	Language      string    `json:"language"`
	ISBN          string    `json:"isbn"`
	ASIN          string    `json:"asin"`
	PublishedYear string    `json:"publishedYear"`
	Chapters      []Chapter `json:"chapters"`
}

// Item is one book found on disk.
type Item struct {
	Dir     string // folder, relative to the source
	Key     string // what identifies the book: its folder, or the file itself when loose
	Audio   []string
	Ebooks  []string // the one to read first
	Cover   string
	Details Details
}

var (
	audioExt = map[string]bool{".mp3": true, ".m4a": true, ".m4b": true, ".mp4": true, ".flac": true}
	// preference order when a folder holds several formats of one book
	ebookRank = map[string]int{".epub": 0, ".cbz": 1, ".cbr": 2, ".pdf": 3, ".azw3": 4, ".mobi": 5}
	discDir   = regexp.MustCompile(`(?i)^(cd|dis[ck]|part)[ _-]*\d+$`)
)

// Scan finds every book under the source.
func Scan(src fs.FS) ([]Item, error) {
	items := map[string]*Item{}
	covers := map[string]string{}
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d != nil && d.IsDir() && p != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return err
		}
		ext := strings.ToLower(path.Ext(p))
		dir := path.Dir(p)
		if discDir.MatchString(path.Base(dir)) {
			dir = path.Dir(dir)
		}
		_, isEbook := ebookRank[ext]
		if ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp" {
			if covers[dir] == "" || strings.HasPrefix(strings.ToLower(d.Name()), "cover") {
				covers[dir] = p
			}
			return nil
		}
		if !audioExt[ext] && !isEbook {
			return nil
		}
		key := dir
		// loose files at the top of a library are each their own book
		if dir == "." || isLibraryRoot(src, dir) {
			key = p
		}
		it := items[key]
		if it == nil {
			it = &Item{Dir: dir, Key: key}
			items[key] = it
		}
		if audioExt[ext] {
			it.Audio = append(it.Audio, p)
		} else {
			it.Ebooks = append(it.Ebooks, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Item, 0, len(keys))
	for _, k := range keys {
		it := items[k]
		sort.Slice(it.Audio, func(a, b int) bool { return naturalLess(it.Audio[a], it.Audio[b]) })
		sort.Slice(it.Ebooks, func(a, b int) bool {
			x, y := ebookRank[strings.ToLower(path.Ext(it.Ebooks[a]))], ebookRank[strings.ToLower(path.Ext(it.Ebooks[b]))]
			return x < y || x == y && it.Ebooks[a] < it.Ebooks[b]
		})
		if k == it.Dir {
			it.Cover = covers[it.Dir]
		}
		it.Details = details(src, it, k)
		out = append(out, *it)
	}
	return out, nil
}

// Gather takes everything under src as one book, however its folders are laid out.
func Gather(src fs.FS) (Item, error) {
	found, err := Scan(src)
	it := Item{Dir: ".", Key: "."}
	for _, f := range found {
		it.Audio = append(it.Audio, f.Audio...)
		it.Ebooks = append(it.Ebooks, f.Ebooks...)
	}
	sort.SliceStable(it.Audio, func(a, b int) bool { return naturalLess(it.Audio[a], it.Audio[b]) })
	sort.SliceStable(it.Ebooks, func(a, b int) bool {
		return ebookRank[strings.ToLower(path.Ext(it.Ebooks[a]))] < ebookRank[strings.ToLower(path.Ext(it.Ebooks[b]))]
	})
	_ = fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		switch ext := strings.ToLower(path.Ext(p)); ext {
		case ".jpg", ".jpeg", ".png", ".webp":
			if err == nil && !d.IsDir() && (it.Cover == "" || strings.HasPrefix(strings.ToLower(d.Name()), "cover")) {
				it.Cover = p
			}
		}
		return nil
	})
	return it, err
}

// A library folder is a top-level folder that holds other folders as well as any loose files.
func isLibraryRoot(src fs.FS, dir string) bool {
	if strings.Contains(dir, "/") {
		return false
	}
	entries, err := fs.ReadDir(src, dir)
	if err != nil {
		return false
	}
	if _, err := fs.Stat(src, dir+"/metadata.json"); err == nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && !discDir.MatchString(e.Name()) {
			return true
		}
	}
	return false
}

func details(src fs.FS, it *Item, key string) Details {
	var d Details
	if key == it.Dir {
		if raw, err := fs.ReadFile(src, it.Dir+"/metadata.json"); err == nil {
			_ = json.Unmarshal(raw, &d)
		}
	}
	d.Title = strings.TrimSpace(d.Title)
	if d.Title == "" {
		if key == it.Dir {
			d.Title = path.Base(it.Dir)
		} else {
			d.Title = strings.TrimSuffix(path.Base(key), path.Ext(key))
		}
	}
	if len(d.Authors) == 0 {
		// Library/Author/.../Book
		if parts := strings.Split(it.Dir, "/"); len(parts) >= 3 {
			d.Authors = []string{parts[1]}
		}
	}
	return d
}

var digits = regexp.MustCompile(`\d+|\D+`)

// naturalLess puts "2" before "10".
func naturalLess(a, b string) bool {
	x, y := digits.FindAllString(a, -1), digits.FindAllString(b, -1)
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		n, errA := strconv.Atoi(x[i])
		m, errB := strconv.Atoi(y[i])
		if errA == nil && errB == nil && n != m {
			return n < m
		}
		return x[i] < y[i]
	}
	return len(x) < len(y)
}

var seriesNumber = regexp.MustCompile(`^(.*?)\s*#\s*([0-9]+(?:\.[0-9]+)?)\s*$`)

// SplitSeries reads "Name #2" into its parts; the number is nil when there isn't one.
func SplitSeries(s string) (string, *float64) {
	if m := seriesNumber.FindStringSubmatch(s); m != nil {
		if n, err := strconv.ParseFloat(m[2], 64); err == nil {
			return m[1], &n
		}
	}
	return strings.TrimSpace(s), nil
}

// year reads a publish year; nil when there is no usable one.
func year(s string) *int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > 9999 {
		return nil
	}
	return &n
}
