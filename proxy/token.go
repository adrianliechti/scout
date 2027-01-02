package proxy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A session token ties a browser to its profile. Each site's cookie has one
// of its own, which counts at that site only: the profile's ID and a
// signature over the site's origin and the ID.
type signer []byte

const keyFile = "session-key"

// openSigner loads the key that signs session tokens from dir, or makes one.
// Without it, browsers that come back get new profiles.
func openSigner(dir string) (signer, error) {
	name := filepath.Join(dir, keyFile)
	key, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		rand.Read(key)
		err = writeNew(name, key, 0o600)
	}
	if err != nil {
		return nil, err
	}
	if len(key) < 32 {
		return nil, errors.New(name + " is too short")
	}
	return key, nil
}

// newID returns 128 random bits, in hex.
func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// validID reports whether id is one of newID: it can be a file name.
func validID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func (s signer) signature(origin, id string) string {
	m := hmac.New(sha256.New, s)
	m.Write([]byte(origin + "\n" + id))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s signer) token(origin, id string) string { return id + "." + s.signature(origin, id) }

// verify returns the profile that token gives a browser at origin, "" for
// none.
func (s signer) verify(origin, token string) string {
	id, signature, _ := strings.Cut(token, ".")
	if !validID(id) || !hmac.Equal([]byte(signature), []byte(s.signature(origin, id))) {
		return ""
	}
	return id
}
