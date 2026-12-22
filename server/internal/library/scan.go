// Package library keeps the database in step with the folders on disk.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ScanReport says what a scan changed. Nothing is ever deleted.
type ScanReport struct {
	Checked, Moved int
	Missing        []string // book ids whose files can't be found
}

// Scan relinks files that were moved or renamed by hand: first by the book id in a folder's
// metadata.json, then by checksum.
func Scan(ctx context.Context, db *pgxpool.Pool, lib fs.FS) (ScanReport, error) {
	var rep ScanReport
	type file struct {
		id, book, key string
		size          int64
		sum           []byte
	}
	rows, err := db.Query(ctx, `select id::text, book_id::text, storage_key, size_bytes, sha256 from public.media_files`)
	if err != nil {
		return rep, err
	}
	var lost []file
	for rows.Next() {
		var f file
		if err := rows.Scan(&f.id, &f.book, &f.key, &f.size, &f.sum); err != nil {
			return rep, err
		}
		rep.Checked++
		if info, err := fs.Stat(lib, f.key); err != nil || info.IsDir() {
			lost = append(lost, f)
		}
	}
	if err := rows.Err(); err != nil {
		return rep, err
	}
	if len(lost) == 0 {
		return rep, nil
	}

	folders := map[string]string{} // book id -> folder
	bySize := map[int64][]string{}
	err = fs.WalkDir(lib, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == "metadata.json" {
			var m struct {
				ID string `json:"percolate_id"`
			}
			if raw, err := fs.ReadFile(lib, p); err == nil && json.Unmarshal(raw, &m) == nil && m.ID != "" {
				folders[m.ID] = path.Dir(p)
			}
			return nil
		}
		if info, err := d.Info(); err == nil {
			bySize[info.Size()] = append(bySize[info.Size()], p)
		}
		return nil
	})
	if err != nil {
		return rep, err
	}

	sums := map[string]string{}
	matches := func(p string, f file) bool {
		info, err := fs.Stat(lib, p)
		if err != nil || info.Size() != f.size {
			return false
		}
		if f.sum == nil {
			return true
		}
		s, ok := sums[p]
		if !ok {
			h := sha256.New()
			r, err := lib.Open(p)
			if err != nil {
				return false
			}
			_, err = io.Copy(h, r)
			r.Close()
			if err != nil {
				return false
			}
			s = string(h.Sum(nil))
			sums[p] = s
		}
		return s == string(f.sum)
	}
	missing := map[string]bool{}
	for _, f := range lost {
		found := ""
		// same name in the folder that carries this book's id
		if dir, ok := folders[f.book]; ok {
			if p := path.Join(dir, path.Base(f.key)); matches(p, f) {
				found = p
			}
		}
		for _, p := range bySize[f.size] {
			if found != "" || f.sum == nil {
				break
			}
			if matches(p, f) {
				found = p
			}
		}
		if found == "" {
			if !missing[f.book] {
				missing[f.book] = true
				rep.Missing = append(rep.Missing, f.book)
			}
			continue
		}
		if _, err := db.Exec(ctx, `update public.media_files set storage_key = $1 where id = $2`, found, f.id); err != nil {
			return rep, err
		}
		rep.Moved++
	}
	return rep, nil
}
