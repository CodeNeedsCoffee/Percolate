// Package koreader knows how KOReader names a document and a place in it.
package koreader

import (
	"archive/zip"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
)

// Digest is KOReader's default document id: an MD5 of 1 KiB samples at growing offsets.
func Digest(f io.ReaderAt) (string, error) {
	h := md5.New()
	buf := make([]byte, 1024)
	offset := int64(0)
	for i := -1; i <= 10; i++ {
		if i >= 0 {
			offset = 1024 << (2 * i)
		}
		n, err := f.ReadAt(buf, offset)
		if n == 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
		h.Write(buf[:n])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Place turns a fraction read into the position string KOReader can jump to: the start of the
// EPUB chapter, or a comic page. It reports false for files it can't work that out for.
func Place(f io.ReaderAt, size int64, mime string, fraction float64) (string, bool) {
	fraction = min(max(fraction, 0), 1)
	switch mime {
	case "application/epub+zip":
		parts, err := spine(f, size)
		if err != nil || len(parts) == 0 {
			return "", false
		}
		var total uint64
		for _, p := range parts {
			total += p
		}
		target, seen := uint64(fraction*float64(total)), uint64(0)
		for i, p := range parts {
			seen += p
			if target < seen || i == len(parts)-1 {
				return "/body/DocFragment[" + strconv.Itoa(i+1) + "]/body", true
			}
		}
	case "application/vnd.comicbook+zip":
		z, err := zip.NewReader(f, size)
		if err != nil {
			return "", false
		}
		pages := 0
		for _, e := range z.File {
			switch strings.ToLower(path.Ext(e.Name)) {
			case ".jpg", ".jpeg", ".png", ".gif", ".webp":
				pages++
			}
		}
		if pages > 0 {
			return strconv.Itoa(max(1, int(fraction*float64(pages)+0.5))), true
		}
	}
	return "", false
}

// spine returns the size of each part of an EPUB, in reading order.
func spine(f io.ReaderAt, size int64) ([]uint64, error) {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return nil, err
	}
	sizes := map[string]uint64{}
	for _, e := range z.File {
		sizes[e.Name] = e.UncompressedSize64
	}
	read := func(name string, into any) error {
		r, err := z.Open(name)
		if err != nil {
			return err
		}
		defer r.Close()
		return xml.NewDecoder(io.LimitReader(r, 4<<20)).Decode(into)
	}
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := read("META-INF/container.xml", &container); err != nil || len(container.Root) == 0 {
		return nil, errors.New("not an EPUB")
	}
	var pkg struct {
		Items []struct {
			ID   string `xml:"id,attr"`
			Href string `xml:"href,attr"`
		} `xml:"manifest>item"`
		Spine []struct {
			Ref string `xml:"idref,attr"`
		} `xml:"spine>itemref"`
	}
	opf := container.Root[0].Path
	if err := read(opf, &pkg); err != nil {
		return nil, err
	}
	hrefs := map[string]string{}
	for _, i := range pkg.Items {
		hrefs[i.ID] = path.Join(path.Dir(opf), i.Href)
	}
	out := make([]uint64, len(pkg.Spine))
	for i, s := range pkg.Spine {
		out[i] = sizes[hrefs[s.Ref]]
	}
	return out, nil
}
