package plugin

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestHold(t *testing.T) {
	oldEvery, oldLimit := holdEvery, Kinds["backup"]
	holdEvery, Kinds["backup"] = 20*time.Millisecond, 2*time.Second
	defer func() { holdEvery, Kinds["backup"] = oldEvery, oldLimit }()

	work := t.TempDir()
	// a child of the script does the work, as with a copying tool
	p := write(t, t.TempDir(), "slow", `sh -c 'for i in 1 2 3 4 5 6 7 8 9 10; do echo . >> ticks; sleep 0.05; done'`)
	p.Kind = "backup"
	var hold atomic.Bool
	r := runner()
	r.Hold = hold.Load
	done := make(chan error, 1)
	go func() { done <- r.Run(context.Background(), p, nil, nil, work) }()
	size := func() int64 {
		info, err := os.Stat(filepath.Join(work, "ticks"))
		if err != nil {
			return 0
		}
		return info.Size()
	}
	for size() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	hold.Store(true)
	time.Sleep(200 * time.Millisecond)
	before := size()
	// longer than the whole time limit: frozen time doesn't count
	time.Sleep(2500 * time.Millisecond)
	if after := size(); after != before {
		t.Fatalf("it carried on while held: %d then %d", before, after)
	}
	hold.Store(false)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if size() != 20 {
		t.Fatal(size())
	}
}
