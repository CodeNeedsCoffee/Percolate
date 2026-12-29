package worker

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxCover = 5 << 20 // as large as a cover somebody sends may be

var coverExt = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

// covers gives a book without a cover the art inside one of its files, a few files at a time.
func (w *Worker) covers(ctx context.Context) error {
	_, noFFmpeg := exec.LookPath("ffmpeg")
	rows, err := w.DB.Query(ctx, `select m.id::text, m.book_id::text, m.kind::text, m.storage_key
		from public.media_files m join public.books b on b.id = m.book_id and b.deleted_at is null
		where (m.kind = 'ebook' or (m.kind = 'audio' and $1))
		  and not exists (select 1 from public.media_files c where c.book_id = m.book_id and c.kind = 'cover')
		  and not exists (select 1 from private.cover_checks k where k.media_id = m.id)
		order by m.book_id, m.ordinal limit 50`, noFFmpeg == nil)
	if err != nil {
		return err
	}
	type f struct{ id, book, kind, key string }
	files, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (f, error) {
		var v f
		return v, r.Scan(&v.id, &v.book, &v.kind, &v.key)
	})
	if err != nil {
		return err
	}
	found := map[string]bool{}
	for _, file := range files {
		if found[file.book] {
			continue
		}
		var art []byte // stays empty for unreadable files, so they aren't retried forever
		if src, err := w.Library.Open(file.key); err == nil {
			art = embeddedCover(ctx, src, file.kind, file.key)
			src.Close()
		}
		if mime := http.DetectContentType(art); coverExt[mime] != "" {
			if err := w.saveCover(ctx, file.book, art, mime); err != nil {
				return err
			}
			found[file.book] = true
		}
		if _, err := w.DB.Exec(ctx, `insert into private.cover_checks values ($1) on conflict do nothing`, file.id); err != nil {
			return err
		}
	}
	return nil
}

// saveCover keeps the picture beside the covers people send, unless the book got one meanwhile.
func (w *Worker) saveCover(ctx context.Context, book string, art []byte, mime string) error {
	name := make([]byte, 16)
	_, _ = rand.Read(name)
	key := ".covers/" + hex.EncodeToString(name) + coverExt[mime]
	if err := errors.Join(w.Library.MkdirAll(".covers", 0o750), w.Library.WriteFile(key, art, 0o640)); err != nil {
		return err
	}
	tag, err := w.DB.Exec(ctx, `insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
		select $1, 'cover', $2, $3, $4 where not exists (
			select 1 from public.media_files where book_id = $1 and kind = 'cover')`, book, key, mime, len(art))
	if err != nil || tag.RowsAffected() == 0 {
		_ = w.Library.Remove(key)
	}
	return err
}

// embeddedCover reads the art inside an audiobook or ebook, or nothing.
func embeddedCover(ctx context.Context, src *os.File, kind, name string) []byte {
	if kind == "audio" {
		return attachedPicture(ctx, src)
	}
	info, err := src.Stat()
	if err != nil {
		return nil
	}
	z, err := zip.NewReader(src, info.Size())
	if err != nil {
		return nil
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".epub":
		return epubCover(z)
	case ".cbz":
		return firstPage(z)
	}
	return nil
}

// capped stops a program that writes more than a cover can be.
type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > maxCover {
		return 0, errors.New("too large for a cover")
	}
	return c.Buffer.Write(p)
}

// attachedPicture copies the picture out of an audio file, shut in as probe is.
func attachedPicture(ctx context.Context, src *os.File) []byte {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", "file,pipe",
		"-i", "/proc/self/fd/3", "-map", "0:v:0", "-frames:v", "1", "-c:v", "copy", "-f", "image2pipe", "pipe:1")
	var out capped
	cmd.Stdout = &out
	cmd.ExtraFiles = []*os.File{src}
	cmd.Env = []string{}
	cmd.WaitDelay = 5 * time.Second
	if cmd.Run() != nil {
		return nil
	}
	return out.Bytes()
}

// entry reads one file of a zip, or nothing if it is larger than a cover may be.
func entry(z *zip.Reader, name string) []byte {
	f, err := z.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCover+1))
	if err != nil || len(data) > maxCover {
		return nil
	}
	return data
}

// epubCover is the picture the book names as its cover: the EPUB 3 property, the EPUB 2 note,
// or failing both a picture called one. Another picture could be anything, so it isn't guessed.
func epubCover(z *zip.Reader) []byte {
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if xml.Unmarshal(entry(z, "META-INF/container.xml"), &container) != nil || len(container.Root) == 0 {
		return nil
	}
	var opf struct {
		Meta []struct {
			Name    string `xml:"name,attr"`
			Content string `xml:"content,attr"`
		} `xml:"metadata>meta"`
		Items []struct {
			ID         string `xml:"id,attr"`
			Href       string `xml:"href,attr"`
			Type       string `xml:"media-type,attr"`
			Properties string `xml:"properties,attr"`
		} `xml:"manifest>item"`
	}
	if xml.Unmarshal(entry(z, container.Root[0].Path), &opf) != nil {
		return nil
	}
	named := ""
	for _, m := range opf.Meta {
		if m.Name == "cover" {
			named = m.Content
		}
	}
	best, href := 0, ""
	for _, i := range opf.Items {
		if !strings.HasPrefix(i.Type, "image/") {
			continue
		}
		rank := 0
		switch {
		case slices.Contains(strings.Fields(i.Properties), "cover-image"):
			rank = 3
		case i.ID == named:
			rank = 2
		case strings.Contains(strings.ToLower(i.ID+" "+i.Href), "cover"):
			rank = 1
		}
		if rank > best {
			best, href = rank, i.Href
		}
	}
	if href, err := url.PathUnescape(href); err == nil && href != "" {
		return entry(z, path.Join(path.Dir(container.Root[0].Path), href))
	}
	return nil
}

// firstPage is a comic's first picture by name.
func firstPage(z *zip.Reader) []byte {
	var pages []string
	for _, f := range z.File {
		switch strings.ToLower(path.Ext(f.Name)) {
		case ".jpg", ".jpeg", ".png", ".webp":
			if !strings.HasPrefix(path.Base(f.Name), ".") {
				pages = append(pages, f.Name)
			}
		}
	}
	if len(pages) == 0 {
		return nil
	}
	return entry(z, slices.Min(pages))
}
