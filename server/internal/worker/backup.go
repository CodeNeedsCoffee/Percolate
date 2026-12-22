// Package worker runs background jobs: scans, backups and clean-up.
package worker

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
)

// Backups are encrypted before they are written, so whatever copies them elsewhere never sees
// their contents. Format: magic, 16-byte salt, then sealed chunks each prefixed by length; the
// last chunk is marked so a truncated file is detected.
var magic = []byte("PCBK1")

const chunk = 1 << 16

func aead(key string, salt []byte) (cipher.AEAD, error) {
	if len(key) < 20 {
		return nil, errors.New("the backup key must be at least 20 characters")
	}
	sum := sha256.Sum256(append([]byte(key), salt...))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonce(n uint64, last bool) []byte {
	out := make([]byte, 12)
	binary.BigEndian.PutUint64(out[3:], n)
	if last {
		out[11] = 1
	}
	return out
}

// Encrypt reads src to its end and writes the encrypted form to dst.
func Encrypt(dst io.Writer, src io.Reader, key string) error {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	g, err := aead(key, salt)
	if err != nil {
		return err
	}
	if _, err := dst.Write(append(append([]byte{}, magic...), salt...)); err != nil {
		return err
	}
	in := bufio.NewReaderSize(src, chunk)
	buf := make([]byte, chunk)
	for n := uint64(0); ; n++ {
		read, err := io.ReadFull(in, buf)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}
		_, peek := in.Peek(1)
		last := peek != nil
		sealed := g.Seal(nil, nonce(n, last), buf[:read], nil)
		if err := binary.Write(dst, binary.BigEndian, uint32(len(sealed))); err != nil {
			return err
		}
		if _, err := dst.Write(sealed); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}

// Decrypt reverses Encrypt and fails on any change or truncation.
func Decrypt(dst io.Writer, src io.Reader, key string) error {
	head := make([]byte, len(magic)+16)
	if _, err := io.ReadFull(src, head); err != nil || string(head[:len(magic)]) != string(magic) {
		return errors.New("not a Percolate backup")
	}
	g, err := aead(key, head[len(magic):])
	if err != nil {
		return err
	}
	for n := uint64(0); ; n++ {
		var size uint32
		if err := binary.Read(src, binary.BigEndian, &size); err != nil {
			return errors.New("the backup is cut short")
		}
		if size > chunk+uint32(g.Overhead()) {
			return errors.New("the backup is damaged")
		}
		sealed := make([]byte, size)
		if _, err := io.ReadFull(src, sealed); err != nil {
			return errors.New("the backup is cut short")
		}
		last := false
		plain, err := g.Open(nil, nonce(n, false), sealed, nil)
		if err != nil {
			last = true
			if plain, err = g.Open(nil, nonce(n, true), sealed, nil); err != nil {
				return errors.New("wrong key, or the backup is damaged")
			}
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}
