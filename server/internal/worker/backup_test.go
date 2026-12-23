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

func TestPasswordLeavesTheAddress(t *testing.T) {
	for _, c := range []struct{ in, address, password string }{
		{"postgres://u:p%40ss@host:5432/db?sslmode=require", "postgres://u@host:5432/db?sslmode=require", "p@ss"},
		{"postgresql://host/db?password=secret&user=u", "postgresql://host/db?user=u", "secret"},
		{"host=db user=u", "host=db user=u", ""},
	} {
		if address, password := splitPassword(c.in); address != c.address || password != c.password {
			t.Errorf("%q: %q %q", c.in, address, password)
		}
	}
}

func TestRestoreSQL(t *testing.T) {
	dump := `CREATE TABLE public.books (id uuid);
COPY auth.sessions (id) FROM stdin;
session
\.
COPY auth.users (id) FROM stdin;
person
\.
COPY private.schema_migrations (name) FROM stdin;
001.sql
\.
COPY public.books (id) FROM stdin;
book
\.
SELECT pg_catalog.setval('public.jobs_id_seq', 3, true);
-- PostgreSQL database dump complete
`
	var out strings.Builder
	if err := RestoreSQL(&out, strings.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	sql := out.String()
	for _, want := range []string{"truncate public.books;", "person", "book", "setval", "commit;"} {
		if !strings.Contains(sql, want) {
			t.Errorf("missing %q in %s", want, sql)
		}
	}
	for _, unwanted := range []string{"session\n", "001.sql", "CREATE TABLE"} {
		if strings.Contains(sql, unwanted) {
			t.Errorf("%q should not be loaded", unwanted)
		}
	}
	if err := RestoreSQL(&out, strings.NewReader("COPY public.books (id) FROM stdin;\n")); err == nil {
		t.Error("a cut dump was accepted")
	}
}
