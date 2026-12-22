package mail

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/mail/mailtest"
)

func fake(t *testing.T) (Account, *mailtest.Server) {
	t.Helper()
	m := mailtest.New(t)
	return Account{Host: m.Host, Port: m.Port, From: "books@example.test", Name: "Shelf"}, m
}

func TestSendAttachment(t *testing.T) {
	a, server := fake(t)
	content := bytes.Repeat([]byte("page\x00\xff"), 200)
	err := a.Send(context.Background(), "reader@kindle.com", "Émile\r\nBcc: x@y.z",
		Attachment{Name: "Émile.epub", Mime: "application/epub+zip", Body: bytes.NewReader(content)})
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(strings.NewReader(server.Messages()[0]))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Bcc") != "" || m.Header.Get("To") != "reader@kindle.com" {
		t.Fatalf("headers: %v", m.Header)
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(m.Body, params["boundary"])
	if _, err := parts.NextPart(); err != nil {
		t.Fatal(err)
	}
	file, err := parts.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := io.ReadAll(file)
	for _, line := range strings.Split(string(encoded), "\r\n") {
		if len(line) > 76 {
			t.Fatal("line too long")
		}
	}
	if file.FileName() != "Émile.epub" {
		t.Fatalf("name: %q", file.FileName())
	}
}

func TestRefusalIsPermanent(t *testing.T) {
	a, server := fake(t)
	server.Refuse("550 no such person")
	err := a.Send(context.Background(), "reader@kindle.com", "x", Attachment{Name: "x.pdf", Mime: "application/pdf", Body: strings.NewReader("x")})
	if err == nil || !Permanent(err) {
		t.Fatalf("got %v", err)
	}
}

func TestNoPlainTextToOtherMachines(t *testing.T) {
	a, _ := fake(t)
	a.Host = "0.0.0.0" // reaches the fake, but isn't a loopback address
	err := a.Send(context.Background(), "reader@kindle.com", "x", Attachment{Name: "x.pdf", Mime: "application/pdf", Body: strings.NewReader("x")})
	if err == nil || !strings.Contains(err.Error(), "encryption") {
		t.Fatalf("got %v", err)
	}
}
