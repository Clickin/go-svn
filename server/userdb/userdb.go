// Package userdb reads svnserve password databases and verifies CRAM-MD5 responses.
package userdb

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/otuschhoff/go-svn/config"
)

// DB is an immutable svnserve password database.
type DB struct {
	doc *config.Document
}

// Parse reads an svnserve password database.
func Parse(r io.Reader) (*DB, error) {
	doc, err := config.Parse(r)
	if err != nil {
		// Config syntax errors can quote the entire password line.
		return nil, errors.New("cannot read svnserve password database")
	}
	return &DB{doc: doc}, nil
}

// Load reads a password database from path.
func Load(path string) (*DB, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return Parse(file)
}

// Challenge returns a fresh CRAM-MD5 challenge for hostname.
//
// Ported from subversion/libsvn_ra_svn/cram.c (1.15.0): make_nonce, svn_ra_svn_cram_server
func Challenge(hostname string) (string, error) {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("<%d.%d@%s>", binary.BigEndian.Uint64(nonce[:]), time.Now().UnixMicro(), hostname), nil
}

// VerifyCRAM checks a "user hexdigest" response and returns the authenticated user.
//
// Ported from subversion/libsvn_ra_svn/cram.c (1.15.0): svn_ra_svn_cram_server, compute_digest
func (db *DB) VerifyCRAM(challenge, response string) (user string, ok bool) {
	sep := strings.LastIndexByte(response, ' ')
	if sep <= 0 || len(response)-sep-1 != 2*md5.Size {
		return "", false
	}
	user = response[:sep]
	// Lookup trims option names, but whitespace in the response is significant.
	if strings.TrimSpace(user) != user {
		return "", false
	}
	password, found := db.doc.Lookup("users", user)
	if !found {
		return "", false
	}
	mac := hmac.New(md5.New, []byte(password))
	mac.Write([]byte(challenge))
	// Compare encoded bytes to enforce Apache's lowercase-only hex syntax.
	var expected [2 * md5.Size]byte
	hex.Encode(expected[:], mac.Sum(nil))
	if subtle.ConstantTimeCompare(expected[:], []byte(response[sep+1:])) != 1 {
		return "", false
	}
	return user, true
}
