package fnp2p

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"io"

	"golang.org/x/crypto/pbkdf2"
)

// Control messages use PBKDF2-SHA1 and AES-128-CFB with an independent IV per direction.
type cfbControl struct {
	rw     io.ReadWriter
	key    []byte
	writer *cipher.StreamWriter
	reader *cipher.StreamReader
}

func newCFBControl(rw io.ReadWriter, token, salt string) *cfbControl {
	return &cfbControl{rw: rw, key: pbkdf2.Key([]byte(token), []byte(salt), 64, 16, sha1.New)}
}
func (c *cfbControl) Write(b []byte) (int, error) {
	if c.writer == nil {
		iv := make([]byte, 16)
		if _, err := io.ReadFull(rand.Reader, iv); err != nil {
			return 0, err
		}
		block, err := aes.NewCipher(c.key)
		if err != nil {
			return 0, err
		}
		for remaining := iv; len(remaining) > 0; {
			n, err := c.rw.Write(remaining)
			if err != nil {
				return 0, err
			}
			if n == 0 {
				return 0, io.ErrShortWrite
			}
			remaining = remaining[n:]
		}
		c.writer = &cipher.StreamWriter{S: cipher.NewCFBEncrypter(block, iv), W: c.rw}
	}
	return c.writer.Write(b)
}
func (c *cfbControl) Read(b []byte) (int, error) {
	if c.reader == nil {
		iv := make([]byte, 16)
		if _, err := io.ReadFull(c.rw, iv); err != nil {
			return 0, err
		}
		block, err := aes.NewCipher(c.key)
		if err != nil {
			return 0, err
		}
		c.reader = &cipher.StreamReader{S: cipher.NewCFBDecrypter(block, iv), R: c.rw}
	}
	return c.reader.Read(b)
}
