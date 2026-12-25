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

const (
	challengeNonceBytes = 8
	cramUsersSection    = "users"
	cramErrMalformed    = "Malformed client response in authentication"
	cramErrUserNotFound = "Username not found"
	cramErrBadPassword  = "Password incorrect"
)

var (
	errInvalidPasswordDB  = errors.New("cannot read svnserve password database")
	errPasswordNotRegular = errors.New("svnserve password database is not a regular file")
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
		return nil, errInvalidPasswordDB
	}
	return &DB{doc: doc}, nil
}

// Load reads a password database from path.
func Load(path string) (*DB, error) {
	file, err := os.Open(path) //nolint:gosec // The administrator configures the database path.
	if err != nil {
		return nil, err //nolint:wrapcheck // Callers may test the *os.PathError, which already names the path.
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err //nolint:wrapcheck // Callers may test the *os.PathError.
	}
	if !info.Mode().IsRegular() {
		return nil, errPasswordNotRegular
	}
	return Parse(file)
}

// Challenge returns a fresh CRAM-MD5 challenge for hostname.
//
// Ported from subversion/libsvn_ra_svn/cram.c (1.15.0): make_nonce, svn_ra_svn_cram_server
func Challenge(hostname string) (string, error) {
	var nonce [challengeNonceBytes]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", fmt.Errorf("generate challenge: %w", err)
	}
	return fmt.Sprintf("<%d.%d@%s>", binary.BigEndian.Uint64(nonce[:]), time.Now().UnixMicro(), hostname), nil
}

// VerifyCRAM checks a "user hexdigest" response and returns the authenticated user.
//
// Ported from subversion/libsvn_ra_svn/cram.c (1.15.0): svn_ra_svn_cram_server, compute_digest
func (db *DB) VerifyCRAM(challenge, response string) (string, bool) {
	user, failure := db.VerifyCRAMResponse(challenge, response)
	return user, failure == ""
}

// VerifyCRAMResponse returns the authenticated user or svnserve's wire failure
// message. Unlike VerifyCRAM this distinguishes unknown users from bad passwords.
func (db *DB) VerifyCRAMResponse(challenge, response string) (string, string) {
	sep := strings.LastIndexByte(response, ' ')
	if sep < 0 || len(response)-sep-1 != 2*md5.Size || strings.IndexByte(response, 0) >= 0 {
		return "", cramErrMalformed
	}
	digest := response[sep+1:]
	for i := range len(digest) {
		c := digest[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			continue
		}
		return "", cramErrMalformed
	}
	user := response[:sep]
	// Lookup trims option names, but whitespace in the response is significant.
	if db == nil || db.doc == nil || user == "" || strings.TrimSpace(user) != user {
		return "", cramErrUserNotFound
	}
	password, found := db.doc.Lookup(cramUsersSection, user)
	if !found {
		return "", cramErrUserNotFound
	}
	mac := hmac.New(md5.New, []byte(password))
	mac.Write([]byte(challenge))
	var sumBuf [md5.Size]byte
	var expected [2 * md5.Size]byte
	hex.Encode(expected[:], mac.Sum(sumBuf[:0]))
	if subtle.ConstantTimeCompare(expected[:], []byte(digest)) != 1 {
		return "", cramErrBadPassword
	}
	return user, ""
}
