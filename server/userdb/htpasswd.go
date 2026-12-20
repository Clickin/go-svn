package userdb

import (
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"strings"
)

// SHAFile parses htpasswd {SHA} entries and returns a Basic password verifier.
// These unsalted hashes are intended only for compatibility with test fixtures.
func SHAFile(data string) func(string, string) bool {
	users := map[string][]byte{}
	for line := range strings.Lines(data) {
		name, value, ok := strings.Cut(strings.TrimSpace(line), ":{SHA}")
		if !ok || name == "" {
			continue
		}
		if sum, e := base64.StdEncoding.DecodeString(value); e == nil && len(sum) == sha1.Size {
			users[name] = sum
		}
	}

	return func(name, password string) bool {
		sum := sha1.Sum([]byte(password))
		return subtle.ConstantTimeCompare(sum[:], users[name]) == 1
	}
}
