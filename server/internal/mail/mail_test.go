package mail

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
)

// fake is a mail server that accepts one message and hands it back.
func fake(t *testing.T, rcptReply string) (Account, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
		say("220 test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch cmd := strings.ToUpper(line); {
			case strings.HasPrefix(cmd, "EHLO"):
				say("250 test")
			case strings.HasPrefix(cmd, "RCPT"):
				say(rcptReply)
			case strings.HasPrefix(cmd, "DATA"):
				say("354 go")
				var body strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					body.WriteString(l)
				}
				got <- body.String()
				say("250 ok")
			case strings.HasPrefix(cmd, "QUIT"):
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	return Account{Host: host, Port: port, From: "books@example.test", Name: "Shelf"}, got
}

func TestSendAttachment(t *testing.T) {
	a, got := fake(t, "250 ok")
	content := bytes.Repeat([]byte("page\x00\xff"), 200)
	err := a.Send(context.Background(), "reader@kindle.com", "Émile\r\nBcc: x@y.z",
		Attachment{Name: "Émile.epub", Mime: "application/epub+zip", Body: bytes.NewReader(content)})
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(strings.NewReader(<-got))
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
	a, _ := fake(t, "550 no such person")
	err := a.Send(context.Background(), "reader@kindle.com", "x", Attachment{Name: "x.pdf", Mime: "application/pdf", Body: strings.NewReader("x")})
	if err == nil || !Permanent(err) {
		t.Fatalf("got %v", err)
	}
}

func TestNoPlainTextToOtherMachines(t *testing.T) {
	a, _ := fake(t, "250 ok")
	a.Host = "0.0.0.0" // reaches the fake, but isn't a loopback address
	err := a.Send(context.Background(), "reader@kindle.com", "x", Attachment{Name: "x.pdf", Mime: "application/pdf", Body: strings.NewReader("x")})
	if err == nil || !strings.Contains(err.Error(), "encryption") {
		t.Fatalf("got %v", err)
	}
}
