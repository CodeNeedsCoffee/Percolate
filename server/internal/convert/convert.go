// Package convert turns comic archives apps can't open into ones they can.
package convert

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/nwaples/rardecode/v2"
)

// Limits on what one archive may unpack to, so a hostile one can't fill the disk or memory.
const (
	maxFiles      = 5000
	maxDictionary = 64 << 20
	rarMark       = "Rar!\x1a\x07"
)

var maxBytes int64 = 4 << 30

// pages are what a comic reader shows; anything else in the archive is left behind.
var pages = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true, ".bmp": true}

// CBZ writes the pages of a CBR to out as a CBZ. Page names are kept, so their order is too.
// Nothing is unpacked to disk.
func CBZ(out io.Writer, in io.Reader) error {
	// the library would also search further in for this mark, which is only for self-extracting
	// programs; older releases of it looped for ever on a file without one
	head := make([]byte, len(rarMark))
	if _, err := io.ReadFull(in, head); err != nil || string(head) != rarMark {
		return errors.New("not a RAR archive")
	}
	rar, err := rardecode.NewReader(io.MultiReader(bytes.NewReader(head), in), rardecode.MaxDictionarySize(maxDictionary))
	if err != nil {
		return fmt.Errorf("not a readable RAR archive: %w", err)
	}
	z := zip.NewWriter(out)
	seen := map[string]bool{}
	var total int64
	count := 0
	for {
		h, err := rar.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the archive is damaged or locked: %w", err)
		}
		if h.IsDir {
			continue
		}
		name := clean(h.Name)
		if name == "" || seen[name] || !(pages[strings.ToLower(path.Ext(name))] || strings.EqualFold(path.Base(name), "ComicInfo.xml")) {
			continue
		}
		seen[name] = true
		if count++; count > maxFiles {
			return errors.New("the archive holds too many files")
		}
		// pictures are compressed already
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: h.ModificationTime})
		if err != nil {
			return err
		}
		n, err := io.Copy(w, io.LimitReader(rar, maxBytes-total+1))
		if err != nil {
			return fmt.Errorf("the archive is damaged or locked: %w", err)
		}
		if total += n; total > maxBytes {
			return errors.New("the archive unpacks to too much")
		}
	}
	if count == 0 {
		return errors.New("the archive holds no pages")
	}
	return z.Close()
}

// clean keeps a name inside the archive.
func clean(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	return strings.TrimPrefix(path.Clean("/"+name), "/")
}
