package worker

import (
	"bytes"
	"strings"
	"testing"
)

func TestEncryptRoundTrip(t *testing.T) {
	key := "a key that is long enough"
	for _, size := range []int{0, 1, chunk, chunk + 1, 3*chunk - 7} {
		plain := bytes.Repeat([]byte{42}, size)
		var sealed, out bytes.Buffer
		if err := Encrypt(&sealed, bytes.NewReader(plain), key); err != nil {
			t.Fatal(err)
		}
		if size > 100 && strings.Contains(sealed.String(), string(plain[:100])) {
			t.Fatal("contents are readable")
		}
		if err := Decrypt(&out, bytes.NewReader(sealed.Bytes()), key); err != nil || !bytes.Equal(out.Bytes(), plain) {
			t.Fatalf("size %d: %v", size, err)
		}
		if err := Decrypt(&bytes.Buffer{}, bytes.NewReader(sealed.Bytes()[:sealed.Len()-1]), key); err == nil {
			t.Fatal("a cut-off backup was accepted")
		}
		if err := Decrypt(&bytes.Buffer{}, bytes.NewReader(sealed.Bytes()), key+"x"); err == nil {
			t.Fatal("the wrong key was accepted")
		}
	}
	if Encrypt(&bytes.Buffer{}, strings.NewReader("x"), "short") == nil {
		t.Fatal("a weak key was accepted")
	}
}
