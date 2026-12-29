package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/library"
)

const (
	thumbWidth = 640
	smallCover = 100 << 10 // already small enough to send as it is
)

// thumbing lets two pictures be resized at once: a grid asks for many and the server is small.
var thumbing = make(chan struct{}, 2)

// thumbnail opens the small copy of a cover, making it the first time it is asked for. It says
// no when the original should be sent instead.
func (a *api) thumbnail(ctx context.Context, key string, original *os.File, info fs.FileInfo) (*os.File, bool) {
	if info.Size() <= smallCover {
		return nil, false
	}
	name := library.ThumbPath(key)
	if f, err := a.library.Open(name); err == nil {
		if made, err := f.Stat(); err == nil && !made.ModTime().Before(info.ModTime()) {
			return f, true
		}
		f.Close()
	}
	select {
	case thumbing <- struct{}{}:
		defer func() { <-thumbing }()
	case <-ctx.Done():
		return nil, false
	}
	small, err := shrink(ctx, original)
	if _, seekErr := original.Seek(0, io.SeekStart); err != nil || seekErr != nil {
		slog.Warn("could not make a thumbnail", "error", errors.Join(err, seekErr))
		return nil, false
	}
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	part := name + "." + hex.EncodeToString(random) // two requests must not write one file
	if err := errors.Join(a.library.MkdirAll(".thumbs", 0o750), a.library.WriteFile(part, small, 0o640),
		a.library.Rename(part, name)); err != nil {
		_ = a.library.Remove(part)
		slog.Warn("could not keep a thumbnail", "error", err)
		return nil, false
	}
	f, err := a.library.Open(name)
	return f, err == nil
}

// shrink runs ffmpeg on a picture somebody sent, shut in as ffprobe is for audio.
func shrink(ctx context.Context, src *os.File) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", "file,pipe",
		"-max_pixels", "50000000", "-i", "/proc/self/fd/3",
		"-vf", "scale='min("+strconv.Itoa(thumbWidth)+",iw)':-2", "-frames:v", "1", "-q:v", "4", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.ExtraFiles = []*os.File{src}
	cmd.Env = []string{}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.Len() == 0 {
		return nil, errors.New("ffmpeg made nothing")
	}
	return out.Bytes(), nil
}
