// Package mail sends one file as an email attachment.
package mail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"time"
)

// Account is the mail account to send from.
type Account struct {
	Host, Port, User, Password, From, Name string
	// TLS overrides the certificate settings, for tests.
	TLS *tls.Config
}

// Attachment is the file to send.
type Attachment struct {
	Name, Mime string
	Body       io.Reader
}

// Permanent says whether trying again would be pointless.
func Permanent(err error) bool {
	var reply *textproto.Error
	return errors.As(err, &reply) && reply.Code >= 500
}

// Send delivers to one address. The connection is always encrypted before the password or the
// message goes over it, except to a server on this machine.
func (a Account) Send(ctx context.Context, to, subject string, file Attachment) error {
	address := net.JoinHostPort(a.Host, a.Port)
	conn, err := (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("could not reach the mail server: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Minute))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	config := a.TLS
	if config == nil {
		config = &tls.Config{ServerName: a.Host, MinVersion: tls.VersionTLS12}
	}
	encrypted := a.Port == "465"
	if encrypted {
		conn = tls.Client(conn, config)
	}
	c, err := smtp.NewClient(conn, a.Host)
	if err != nil {
		return err
	}
	defer c.Close()
	if !encrypted {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(config); err != nil {
				return err
			}
		} else if ip := net.ParseIP(a.Host); a.Host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return errors.New("the mail server offers no encryption")
		}
	}
	if a.User != "" {
		if err := c.Auth(smtp.PlainAuth("", a.User, a.Password, a.Host)); err != nil {
			return fmt.Errorf("the mail server refused the sign-in: %w", err)
		}
	}
	recipient, err := mail.ParseAddress(to)
	if err != nil {
		return errors.New("that is not an email address")
	}
	if err := c.Mail(a.From); err != nil {
		return err
	}
	if err := c.Rcpt(recipient.Address); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if err := a.write(w, recipient.Address, subject, file); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = c.Quit() // the message is accepted by now
	return nil
}

func (a Account) write(w io.Writer, to, subject string, file Attachment) error {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	boundary := hex.EncodeToString(raw)
	from := mail.Address{Name: a.Name, Address: a.From}
	// mime.FormatMediaType encodes names that aren't plain ASCII, and rules out header injection
	_, err := fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@percolate>\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%s\r\n\r\n"+
		"--%s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nSent from Percolate.\r\n"+
		"--%s\r\nContent-Type: %s\r\nContent-Disposition: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		from.String(), to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), boundary,
		boundary, boundary, boundary, mime.FormatMediaType(file.Mime, map[string]string{"name": file.Name}),
		mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
	if err != nil {
		return err
	}
	lines := &wrap{w: w}
	enc := base64.NewEncoder(base64.StdEncoding, lines)
	if _, err := io.Copy(enc, file.Body); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "\r\n--%s--\r\n", boundary)
	return err
}

// wrap breaks base64 into the 76-character lines mail requires.
type wrap struct {
	w    io.Writer
	used int
}

func (l *wrap) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if l.used == 76 {
			if _, err := io.WriteString(l.w, "\r\n"); err != nil {
				return 0, err
			}
			l.used = 0
		}
		take := min(76-l.used, len(p))
		if _, err := l.w.Write(p[:take]); err != nil {
			return 0, err
		}
		l.used += take
		p = p[take:]
	}
	return n, nil
}
