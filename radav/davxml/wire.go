// Package davxml defines the Subversion DAV wire conventions shared by client and server.
package davxml

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"regexp"
	"strings"
	"unicode/utf8"
)

// XML namespaces used by DAV live properties, reports and dead properties.
const (
	DAV     = "DAV:"
	SVN     = "svn:"
	DAVSVN  = "http://subversion.tigris.org/xmlns/dav/"
	SVNProp = "http://subversion.tigris.org/xmlns/svn/"
	Custom  = "http://subversion.tigris.org/xmlns/custom/"
)

// Absent marks a missing property in an atomic PROPPATCH (svn_dav_protocol.h:55-56).
const Absent = "absent"

// Svndiff is the media type for Subversion text deltas.
const Svndiff = "application/vnd.svn-svndiff"

// HTTP header names (svn_dav.h).
const (
	DAVHeader           = "DAV"
	Label               = "Label"
	Depth               = "Depth"
	CreationDate        = "X-SVN-Creation-Date"
	LockOwner           = "X-SVN-Lock-Owner"
	LockToken           = "Lock-Token"
	Options             = "X-SVN-Options"
	VersionName         = "X-SVN-Version-Name"
	DeltaBase           = "X-SVN-VR-Base"
	YoungestRev         = "SVN-Youngest-Rev"
	RepositoryUUID      = "SVN-Repository-UUID"
	RepositoryMergeInfo = "SVN-Repository-MergeInfo"
	RepositoryRoot      = "SVN-Repository-Root"
	MeResource          = "SVN-Me-Resource"
	RevRootStub         = "SVN-Rev-Root-Stub"
	RevStub             = "SVN-Rev-Stub"
	TxnRootStub         = "SVN-Txn-Root-Stub"
	TxnStub             = "SVN-Txn-Stub"
	VTxnRootStub        = "SVN-VTxn-Root-Stub"
	VTxnStub            = "SVN-VTxn-Stub"
	AllowBulkUpdates    = "SVN-Allow-Bulk-Updates"
	SupportedPosts      = "SVN-Supported-Posts"
)

// Error is a DAV error response. Clients accept human-readable in any
// namespace, including svn: on older servers.
type Error struct {
	XMLName xml.Name
	Marker  struct{} `xml:"svn: error"`
	Human   struct {
		Namespace string `xml:"xmlns,attr"`
		Code      string `xml:"errcode,attr"`
		Text      string `xml:",chardata"`
	} `xml:"human-readable"`
}

const (
	propertyColonEscape  = "__svn_colon__"
	maxColonEscapePasses = 16
)

var (
	invalidQualifiedProperty = regexp.MustCompile(`(<\/?[A-Za-z_][A-Za-z0-9_.-]*:[A-Za-z_][A-Za-z0-9_.-]*):([A-Za-z_][A-Za-z0-9_.-]*)`)
	colonEscapeReplacement   = []byte("${1}" + propertyColonEscape + "${2}") //nolint:gochecknoglobals // immutable regexp replacement template
)

func isXMLTagChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == '-'
}

func tagColonCount(tag []byte) (int, int) {
	colons, consumed := 0, 0
	if len(tag) > 0 && tag[0] == '/' {
		consumed = 1
	}
	for consumed < len(tag) {
		b := tag[consumed]
		if b == ':' {
			colons++
		} else if !isXMLTagChar(b) {
			break
		}
		consumed++
	}
	return colons, consumed
}

// hasMultiplyQualifiedTag reports whether body contains an XML element tag
// name with two or more colons (e.g. <C:matrix:root>), avoiding regexp
// scanning and full-buffer copying on standard DAV XML payloads.
func hasMultiplyQualifiedTag(body []byte) bool {
	for len(body) > 0 {
		lt := bytes.IndexByte(body, '<')
		if lt < 0 {
			return false
		}
		body = body[lt+1:]
		colons, n := tagColonCount(body)
		if colons >= 2 {
			return true
		}
		body = body[n:]
	}
	return false
}

// PropertyDecoder accepts Apache custom tags like <C:matrix:root> or
// <C:a:b:c>, which encoding/xml otherwise rejects as multiply qualified.
func PropertyDecoder(body []byte) *xml.Decoder {
	for range maxColonEscapePasses {
		if !hasMultiplyQualifiedTag(body) {
			break
		}
		next := invalidQualifiedProperty.ReplaceAll(body, colonEscapeReplacement)
		if bytes.Equal(next, body) {
			break
		}
		body = next
	}
	return xml.NewDecoder(bytes.NewReader(body))
}

// WireName maps a repository property to its DAV namespace and local name.
func WireName(name string) xml.Name {
	if local, ok := strings.CutPrefix(name, SVN); ok {
		return xml.Name{Space: SVNProp, Local: local}
	}
	return xml.Name{Space: Custom, Local: name}
}

// PropertyName reverses WireName after PropertyDecoder, ignoring live properties.
func PropertyName(name xml.Name) string {
	switch name.Space {
	case SVNProp:
		return SVN + name.Local
	case Custom:
		return strings.ReplaceAll(name.Local, propertyColonEscape, ":")
	}
	return ""
}

// EncodeValue returns XML-safe property text and its optional encoding attribute.
func EncodeValue(value []byte) (string, string) {
	if value == nil {
		return "", ""
	}
	if !xmlSafe(value) {
		return base64.StdEncoding.EncodeToString(value), "base64"
	}
	if !bytes.ContainsAny(value, "&<>'\"\t\n\r") {
		return string(value), ""
	}
	var output strings.Builder
	_ = xml.EscapeText(&output, value)
	return output.String(), ""
}

func xmlSafe(value []byte) bool {
	for i := 0; i < len(value); {
		b := value[i]
		if b < utf8.RuneSelf {
			if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
				return false
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(value[i:])
		if r == utf8.RuneError && size == 1 || r == 0xfffe || r == 0xffff {
			return false
		}
		i += size
	}
	return true
}
