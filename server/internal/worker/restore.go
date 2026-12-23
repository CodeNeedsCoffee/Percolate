package worker

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

const indexName = "books-index.enc"

// Copy is one line of the list of copied library files.
type Copy struct {
	ID   string    // the copy is books/<ID>.enc
	Key  string    // where the file belongs in the library
	Gone time.Time // zero while something still refers to it
}

// ReadIndex reads the list of copies in a backup folder.
func ReadIndex(backup *os.Root, key string) ([]Copy, error) {
	f, err := backup.Open(indexName)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var plain bytes.Buffer
	if err := Decrypt(&plain, f, key); err != nil {
		return nil, err
	}
	var out []Copy
	for line := range strings.Lines(plain.String()) {
		parts := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(parts) < 2 {
			continue
		}
		c := Copy{ID: parts[0], Key: parts[1]}
		if len(parts) > 2 {
			c.Gone, _ = time.Parse(time.RFC3339, parts[2])
		}
		out = append(out, c)
	}
	return out, nil
}

// RestoreBooks puts the copied files of a backup back where they belong under dest. Files
// already there are left alone, so it can be run again after a failure.
func RestoreBooks(backup, dest *os.Root, key string) (restored, present int, err error) {
	index, err := ReadIndex(backup, key)
	if err != nil {
		return 0, 0, fmt.Errorf("can't read the list of copies: %w", err)
	}
	var failures []error
	for _, c := range index {
		if _, err := dest.Stat(c.Key); err == nil {
			present++
			continue
		}
		if err := restoreOne(backup, dest, c, key); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", c.Key, err))
			continue
		}
		restored++
	}
	return restored, present, errors.Join(failures...)
}

func restoreOne(backup, dest *os.Root, c Copy, key string) error {
	src, err := backup.Open("books/" + c.ID + ".enc")
	if err != nil {
		return err
	}
	defer src.Close()
	if err := dest.MkdirAll(path.Dir(c.Key), 0o750); err != nil {
		return err
	}
	part := c.Key + ".restoring"
	f, err := dest.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	err = errors.Join(Decrypt(f, src, key), f.Close())
	if err == nil {
		err = dest.Rename(part, c.Key)
	}
	if err != nil {
		if rmErr := dest.Remove(part); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
	}
	return err
}

// the parts of the sign-in service that make somebody the same person after a restore
var signInTables = map[string]bool{"auth.users": true, "auth.identities": true, "auth.mfa_factors": true}

// RestoreSQL turns a database dump into statements that load its rows into a database that
// already has Percolate's tables: a new project the server has started against once.
func RestoreSQL(dst io.Writer, dump io.Reader) error {
	all, err := io.ReadAll(dump)
	if err != nil {
		return err
	}
	text := string(all)
	if !strings.Contains(text, "PostgreSQL database dump complete") {
		return errors.New("the dump is cut short")
	}
	var load strings.Builder
	var empty []string
	var copying, wanted bool
	for line := range strings.Lines(text) {
		switch {
		case copying:
			if wanted {
				load.WriteString(line)
			}
			copying = strings.TrimSuffix(line, "\n") != `\.`
		case strings.HasPrefix(line, "COPY ") && strings.HasSuffix(line, " FROM stdin;\n"):
			table, _, _ := strings.Cut(strings.TrimPrefix(line, "COPY "), " ")
			ours := (strings.HasPrefix(table, "public.") || strings.HasPrefix(table, "private.")) && table != "private.schema_migrations"
			copying, wanted = true, ours || signInTables[table]
			if ours {
				empty = append(empty, table)
			}
			if wanted {
				load.WriteString(line)
			}
		case strings.HasPrefix(line, "SELECT pg_catalog.setval('public.") || strings.HasPrefix(line, "SELECT pg_catalog.setval('private."):
			load.WriteString(line)
		}
	}
	if len(empty) == 0 {
		return errors.New("there is nothing of Percolate's in that dump")
	}
	// triggers and reference checks stay off while rows arrive in the dump's order
	_, err = fmt.Fprintf(dst, "begin;\nset local session_replication_role = replica;\ntruncate %s;\n%scommit;\n",
		strings.Join(empty, ", "), load.String())
	return err
}
