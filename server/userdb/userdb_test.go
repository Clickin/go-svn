package userdb

import (
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	rfcChallenge = "<1896.697170952@postoffice.reston.mci.net>"
	rfcDigest    = "b913a602c7eda7a495b4e6e7334d3890"
)

func TestParse(t *testing.T) {
	db, err := Parse(strings.NewReader(`[DEFAULT]
defaultUser = other
[UsErS]
# ignored = comment
Alice = old
alice = lower
Alice = two
  words
expanded = %(Alice)s!
blank =
[other]
bob = other
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user, password string
		want           bool
	}{
		{"Alice", "two words", true},
		{"Alice", "old", false},
		{"alice", "lower", false},
		{"alice", "two words", true},
		{"ALICE", "two words", true},
		{"expanded", "two words!", true},
		{"blank", "", true},
		{"missing", "", false},
		{"ignored", "comment", false},
		// Apache falls back to [DEFAULT] for names absent from [users].
		{"defaultUser", "other", true},
		{"bob", "other", false},
	} {
		// Mirror the unexported CRAM-MD5 client in rasvn/sasl.go.
		mac := hmac.New(md5.New, []byte(tc.password))
		mac.Write([]byte(rfcChallenge))
		user, ok := db.VerifyCRAM(rfcChallenge, tc.user+" "+hex.EncodeToString(mac.Sum(nil)))
		if ok != tc.want || ok && user != tc.user {
			t.Errorf("user %q: got (%q, %v), want success %v", tc.user, user, ok, tc.want)
		}
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passwd")
	if _, err := Load(path); !os.IsNotExist(err) {
		t.Fatal("expected missing file error")
	}
	if err := os.WriteFile(path, []byte("[users]\ntim = tanstaaftanstaaf\n"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if user, ok := db.VerifyCRAM(rfcChallenge, "tim "+rfcDigest); !ok || user != "tim" {
		t.Fatal("RFC 2195 vector rejected")
	}
	if _, err := Parse(strings.NewReader("[users]\n tim = secret")); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("expected a sanitized parse error")
	}
}

func TestVerifyCRAMRejects(t *testing.T) {
	db, err := Parse(strings.NewReader("[users]\ntim = tanstaaftanstaaf\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, response := range []string{
		"", rfcDigest, " " + rfcDigest, "unknown " + rfcDigest,
		"tim  " + rfcDigest, " tim " + rfcDigest, "tim " + rfcDigest + " ",
		"tim " + rfcDigest[1:], "tim " + rfcDigest + "0", "tim g" + rfcDigest[1:],
		"tim " + strings.ToUpper(rfcDigest), "tim 0" + rfcDigest[1:],
	} {
		if user, ok := db.VerifyCRAM(rfcChallenge, response); ok || user != "" {
			t.Errorf("accepted %q", response)
		}
	}
}

func TestChallenge(t *testing.T) {
	format := regexp.MustCompile(`^<[0-9]+\.[0-9]{16}@svn\.example>$`)
	seen := make(map[string]bool)
	for range 100 {
		c, err := Challenge("svn.example")
		if err != nil || !format.MatchString(c) || seen[c] {
			t.Fatalf("invalid or repeated challenge %q: %v", c, err)
		}
		seen[c] = true
	}
}

func FuzzVerifyCRAM(f *testing.F) {
	db, err := Parse(strings.NewReader("[users]\ntim = tanstaaftanstaaf\n"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(rfcChallenge, "tim "+rfcDigest)
	f.Add(rfcChallenge, "TIM "+rfcDigest)
	f.Add(rfcChallenge, "unknown "+rfcDigest)
	f.Add("", "")
	f.Fuzz(func(t *testing.T, challenge, response string) {
		user, ok := db.VerifyCRAM(challenge, response)
		if ok && (strings.ToLower(user) != "tim" || !strings.HasPrefix(response, user+" ")) {
			t.Fatal("authenticated a missing user")
		}
	})
}
