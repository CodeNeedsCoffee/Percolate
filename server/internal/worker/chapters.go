package worker

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/importer"
)

const mostChapters = 5000

// Chapters reads the chapters marked inside a book's audio files, in the order given. A file without
// any is a chapter itself when there are several. None are returned if a file can't be read, since
// every later one would then be out of place.
func Chapters(ctx context.Context, library *os.Root, files []string) (all []importer.Chapter) {
	start := 0.0
	for _, name := range files {
		found, length := chaptersOf(ctx, library, name)
		if length <= 0 {
			return nil
		}
		if len(found) == 0 && len(files) > 1 {
			found = []importer.Chapter{{Title: strings.TrimSuffix(path.Base(name), path.Ext(name)), End: length}}
		}
		for _, c := range found {
			all = append(all, importer.Chapter{Title: c.Title, Start: start + c.Start, End: start + min(c.End, length)})
		}
		start += length
	}
	if len(all) > mostChapters {
		return nil
	}
	return all
}

// chaptersOf runs ffprobe, shut in as probe is.
func chaptersOf(ctx context.Context, library *os.Root, name string) (found []importer.Chapter, length float64) {
	src, err := library.Open(name)
	if err != nil {
		return nil, 0
	}
	defer src.Close()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-show_entries",
		"format=duration:chapter=start_time,end_time:chapter_tags=title", "-of", "json", "/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{src}
	cmd.Env = []string{}
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, 0
	}
	return readChapters(out)
}

func readChapters(out []byte) (found []importer.Chapter, length float64) {
	var said struct {
		Chapters []struct {
			Start string `json:"start_time"`
			End   string `json:"end_time"`
			Tags  struct {
				Title string `json:"title"`
			} `json:"tags"`
		} `json:"chapters"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(out, &said) != nil {
		return nil, 0
	}
	length, _ = strconv.ParseFloat(said.Format.Duration, 64)
	for i, c := range said.Chapters {
		start, errStart := strconv.ParseFloat(c.Start, 64)
		end, errEnd := strconv.ParseFloat(c.End, 64)
		if errStart != nil || errEnd != nil || end <= start {
			continue
		}
		title := strings.ToValidUTF8(strings.ReplaceAll(strings.TrimSpace(c.Tags.Title), "\x00", ""), "")
		if r := []rune(title); len(r) > 200 {
			title = string(r[:200])
		}
		if title == "" {
			title = "Chapter " + strconv.Itoa(i+1)
		}
		found = append(found, importer.Chapter{Title: title, Start: start, End: end})
	}
	return found, length
}
