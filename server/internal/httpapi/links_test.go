package httpapi

import (
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
)

func TestStreamAddressSurvivesARestart(t *testing.T) {
	u := auth.User{ID: "u", AAL: "aal1", Claims: `{"sub":"u"}`}
	token, _, err := newLinks("key", "db").add(u, "file")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := newLinks("key", "db").get(token)
	if !ok || got.User != u || got.File != "file" {
		t.Fatalf("%v %+v", ok, got)
	}
	if _, ok := newLinks("another", "db").get(token); ok {
		t.Fatal("a different server read it")
	}
	changed := []byte(token)
	changed[len(changed)/2] ^= 1
	if _, ok := newLinks("key", "db").get(string(changed)); ok {
		t.Fatal("a changed address was accepted")
	}
}
