package httpapi

import (
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"os"
	"os/exec"
	"testing"
)

func TestThumbnail(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	noise := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	for i := range noise.Pix {
		noise.Pix[i] = byte(rand.Uint32())
	}
	f, err := root.Create("cover.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, noise); err != nil {
		t.Fatal(err)
	}
	f.Close()
	a := &api{library: root}
	original, err := root.Open("cover.png")
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	info, _ := original.Stat()
	for range 2 { // made, then read back
		small, ok := a.thumbnail(context.Background(), "cover.png", original, info)
		if !ok {
			t.Fatal("no thumbnail")
		}
		got, err := jpeg.DecodeConfig(small)
		small.Close()
		if err != nil || got.Width != 640 || got.Height != 480 {
			t.Fatalf("%dx%d %v", got.Width, got.Height, err)
		}
	}
}
