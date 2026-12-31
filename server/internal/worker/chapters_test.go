package worker

import "testing"

func TestReadChapters(t *testing.T) {
	found, length := readChapters([]byte(`{"chapters":[{"start_time":"0.000000","end_time":"10.5","tags":{"title":" Opening "}},
		{"start_time":"10.5","end_time":"10.5","tags":{"title":"Empty"}},{"start_time":"10.5","end_time":"60.0"}],"format":{"duration":"60.02"}}`))
	if length != 60.02 || len(found) != 2 || found[0].Title != "Opening" || found[1].Title != "Chapter 3" || found[1].Start != 10.5 {
		t.Fatalf("%v %+v", length, found)
	}
	if found, length := readChapters([]byte("no")); found != nil || length != 0 {
		t.Fatal("read what isn't there")
	}
}
