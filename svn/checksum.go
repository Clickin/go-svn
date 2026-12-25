package svn

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

// ChecksumKind identifies a digest algorithm used by Subversion.
type ChecksumKind uint8

// Checksum algorithms, numbered as in svn_checksum_kind_t.
const (
	ChecksumMD5 ChecksumKind = iota
	ChecksumSHA1
	ChecksumFNV1a32

	fnv1a32Size   = 4
	fnv1a32Offset = uint32(2166136261)
	fnv1a32Prime  = uint32(16777619)
	md5Prefix     = "$md5 $"
	md5AltPrefix  = "$md5$"
	sha1Prefix    = "$sha1$"
	fnv1a32Prefix = "$fnv1$"
)

// Checksum is a digest together with the algorithm that produced it.
type Checksum struct {
	Kind   ChecksumKind
	Digest []byte
}

// Digests of empty content, one per supported algorithm. Treat them as read-only.
var (
	EmptyMD5     = Sum(ChecksumMD5, nil)     //nolint:gochecknoglobals // Exported API; a digest slice cannot be a constant.
	EmptySHA1    = Sum(ChecksumSHA1, nil)    //nolint:gochecknoglobals // Exported API; a digest slice cannot be a constant.
	EmptyFNV1a32 = Sum(ChecksumFNV1a32, nil) //nolint:gochecknoglobals // Exported API; a digest slice cannot be a constant.
)

func (kind ChecksumKind) String() string {
	switch kind {
	case ChecksumMD5:
		return "md5"
	case ChecksumSHA1:
		return "sha1"
	case ChecksumFNV1a32:
		return "fnv1"
	default:
		return fmt.Sprintf("ChecksumKind(%d)", kind)
	}
}

// Sum returns the checksum of data. An unknown kind yields a Checksum without a digest.
func Sum(kind ChecksumKind, data []byte) Checksum {
	var digest []byte
	switch kind {
	case ChecksumMD5:
		sum := md5.Sum(data)
		digest = sum[:]
	case ChecksumSHA1:
		sum := sha1.Sum(data)
		digest = sum[:]
	case ChecksumFNV1a32:
		h := fnv1a32Offset
		for _, b := range data {
			h ^= uint32(b)
			h *= fnv1a32Prime
		}
		digest = make([]byte, fnv1a32Size)
		binary.BigEndian.PutUint32(digest, h)
	default:
		return Checksum{Kind: kind}
	}
	return Checksum{Kind: kind, Digest: digest}
}

// ParseChecksum parses a serialized ("$md5 $...", "$sha1$...", "$fnv1$...") or bare hex checksum.
func ParseChecksum(value string) (Checksum, error) {
	if hexDigest, ok := strings.CutPrefix(value, md5Prefix); ok {
		return ParseChecksumHex(ChecksumMD5, hexDigest)
	}
	if hexDigest, ok := strings.CutPrefix(value, md5AltPrefix); ok {
		return ParseChecksumHex(ChecksumMD5, hexDigest)
	}
	if hexDigest, ok := strings.CutPrefix(value, sha1Prefix); ok {
		return ParseChecksumHex(ChecksumSHA1, hexDigest)
	}
	if hexDigest, ok := strings.CutPrefix(value, fnv1a32Prefix); ok {
		return ParseChecksumHex(ChecksumFNV1a32, hexDigest)
	}
	switch len(value) {
	case md5.Size * 2:
		return ParseChecksumHex(ChecksumMD5, value)
	case sha1.Size * 2:
		return ParseChecksumHex(ChecksumSHA1, value)
	case fnv1a32Size * 2:
		return ParseChecksumHex(ChecksumFNV1a32, value)
	default:
		return Checksum{}, NewError(ErrBadChecksumParse, "invalid checksum prefix or length")
	}
}

// ParseChecksumHex decodes a fixed-length hex digest for kind.
func ParseChecksumHex(kind ChecksumKind, value string) (Checksum, error) {
	want := checksumSize(kind)
	if want == 0 {
		return Checksum{}, NewError(ErrBadChecksumKind, kind.String())
	}
	if len(value) != want*2 {
		return Checksum{}, NewError(ErrBadChecksumParse, fmt.Sprintf("%s checksum has %d hex digits, want %d", kind, len(value), want*2))
	}
	digest, err := hex.DecodeString(value)
	if err != nil {
		return Checksum{}, Wrap(ErrBadChecksumParse, "", err)
	}
	return Checksum{Kind: kind, Digest: digest}, nil
}

func checksumSize(kind ChecksumKind) int {
	switch kind {
	case ChecksumMD5:
		return md5.Size
	case ChecksumSHA1:
		return sha1.Size
	case ChecksumFNV1a32:
		return fnv1a32Size
	default:
		return 0
	}
}

// Hex returns the digest as lowercase hexadecimal, without a kind prefix.
func (checksum Checksum) Hex() string { return hex.EncodeToString(checksum.Digest) }

func (checksum Checksum) String() string { return checksum.Hex() }

// Serialize returns the kind-prefixed form that ParseChecksum accepts, such as "$sha1$...".
func (checksum Checksum) Serialize() string {
	var prefix string
	switch checksum.Kind {
	case ChecksumMD5:
		prefix = md5Prefix
	case ChecksumSHA1:
		prefix = sha1Prefix
	case ChecksumFNV1a32:
		prefix = fnv1a32Prefix
	default:
		prefix = "$" + checksum.Kind.String() + "$"
	}
	return prefix + checksum.Hex()
}

// Equal reports whether both the kinds and the digests match.
func (checksum Checksum) Equal(other Checksum) bool {
	return checksum.Kind == other.Kind && bytes.Equal(checksum.Digest, other.Digest)
}

// IsEmpty reports whether checksum matches the empty-content digest for its kind.
func (checksum Checksum) IsEmpty() bool {
	switch checksum.Kind {
	case ChecksumMD5:
		return bytes.Equal(checksum.Digest, EmptyMD5.Digest)
	case ChecksumSHA1:
		return bytes.Equal(checksum.Digest, EmptySHA1.Digest)
	case ChecksumFNV1a32:
		return bytes.Equal(checksum.Digest, EmptyFNV1a32.Digest)
	default:
		return len(checksum.Digest) == 0
	}
}
