package dav

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/otuschhoff/go-svn/radav/davxml"
	"github.com/otuschhoff/go-svn/svn"
)

type element struct {
	XMLName xml.Name
	Text    string     `xml:",chardata"`
	Attrs   []xml.Attr `xml:",any,attr"`
}

func (x element) attr(name string) string {
	for _, a := range x.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

type find struct {
	XMLName xml.Name  `xml:"DAV: propfind"`
	Names   *struct{} `xml:"DAV: propname"`
	Prop    *struct {
		Items []element `xml:",any"`
	} `xml:"DAV: prop"`
}

func (q *request) propfind() error {
	depth := q.r.Header.Get(davxml.Depth)
	switch depth {
	case "0", "1":
	case "", "infinity":
		q.w.WriteHeader(403)
		return nil
	default:
		return svn.ErrIncorrectParams
	}
	// httpd's default LimitXMLRequestBody bounds the tag repair buffer.
	const limit = 1_000_000
	body, err := io.ReadAll(io.LimitReader(q.r.Body, limit+1))
	if err != nil {
		return svn.ErrIncorrectParams
	}
	if len(body) > limit {
		q.w.WriteHeader(http.StatusRequestEntityTooLarge)
		return nil
	}
	var f find
	if e := decodeXML(davxml.PropertyDecoder(body), &f); e != nil && e != io.EOF {
		return e
	}
	if f.Prop != nil {
		for i := range f.Prop.Items {
			n := &f.Prop.Items[i].XMLName
			if n.Space == davxml.Custom {
				n.Local = davxml.PropertyName(*n)
			}
		}
	}
	if q.r.Header.Get(davxml.Label) != "" {
		q.w.Header().Set("Vary", davxml.Label)
	}
	var b bytes.Buffer
	b.WriteString(declaration + `<D:multistatus xmlns:D="` + davxml.DAV + `" xmlns:S="` + davxml.SVNProp + `" xmlns:C="` + davxml.Custom + `" xmlns:V="` + davxml.DAVSVN + `">`)
	children, e := q.response(&b, &f, q.name)
	if e != nil {
		return e
	}
	if depth == "1" {
		for _, child := range children {
			if _, e = q.response(&b, &f, path.Join(q.name, child.Path)); e != nil {
				return e
			}
		}
	}
	b.WriteString("</D:multistatus>\n")
	q.send(207, xmlType, &b)
	return nil
}

func (q *request) node(name string) (*svn.Dirent, svn.Props, svn.Revnum, error) {
	d, e := q.Stat(q.ctx, name, q.rev)
	if e != nil {
		return nil, nil, -1, e
	}
	if d == nil {
		return nil, nil, -1, svn.ErrFSNotFound
	}
	props, stable, e := q.NodeMetadata(q.ctx, name, q.rev)
	return d, props, stable, e
}

func etag(d *svn.Dirent, name string) string {
	weak := ""
	if d.Kind == svn.NodeDir {
		weak = "W/"
	}
	return fmt.Sprintf(`%s"%d//%s"`, weak, d.CreatedRev, name)
}

// httpd escapes the response URI with lowercase hex, unlike SVN's checked-in href.
func publicURI(name string) string {
	s := []byte(uri(name))
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' {
			for j := i + 1; j <= i+2; j++ {
				if s[j] >= 'A' && s[j] <= 'F' {
					s[j] += 'a' - 'A'
				}
			}
			i += 2
		}
	}
	return string(s)
}
func href(u string) string { return "<D:href>" + escape(u) + "</D:href>" }
func encoded(v []byte, prefix string) (string, string) {
	text, encoding := davxml.EncodeValue(v)
	if encoding != "" {
		return " " + prefix + `encoding="` + encoding + `"`, text
	}
	return "", text
}

// liveprops.c and deadprops.c. Keep duplicate getcontenttype values for
// allprop: httpd also contributes the MIME mapping of the public resource.
func (q *request) response(b *bytes.Buffer, f *find, name string) ([]svn.Dirent, error) {
	var ok, missing strings.Builder
	seen := map[xml.Name]bool{}
	add := func(ns, key, attrs, value string) {
		n := xml.Name{Space: ns, Local: key}
		seen[n] = true
		if f.Prop != nil && !slices.ContainsFunc(f.Prop.Items, func(i element) bool { return i.XMLName == n }) {
			return
		}
		tag := map[string]string{davxml.DAV: "D:", davxml.DAVSVN: "V:", davxml.SVNProp: "S:", davxml.Custom: "C:"}[ns] + key
		if f.Names != nil {
			value = ""
			attrs = ""
		}
		fmt.Fprintf(&ok, "<%s%s>%s</%s>", tag, attrs, value, tag)
	}
	live := func(k, v string) { add(davxml.DAV, k, "", v) }
	vendor := func(k, v string) { add(davxml.DAVSVN, k, "", v) }
	var props svn.Props
	var children []svn.Dirent
	var e error
	u := q.root + "/!svn/" + q.kind
	bln := fmt.Sprintf("%s/!svn/bln/%d", q.root, q.rev)
	var d *svn.Dirent
	var date, author string
	collection := false
	switch q.kind {
	case "vcc", "me":
		if q.kind == "vcc" {
			u += "/default"
		}
		live("checked-in", href(bln))
	case "rev", "bln":
		u = bln
		props, e = q.RevProps(q.ctx, q.rev)
		if e != nil {
			return nil, e
		}
		live("resourcetype", "<D:baseline/>")
		live("getetag", "")
		live("baseline-collection", href(fmt.Sprintf("%s/!svn/bc/%d/", q.root, q.rev)))
		live("version-name", fmt.Sprint(q.rev))
	default:
		var stable svn.Revnum
		d, props, stable, e = q.node(name)
		if e != nil {
			return nil, e
		}
		date, author = string(props["svn:entry:committed-date"]), string(props["svn:entry:last-author"])
		for k := range props {
			if strings.HasPrefix(k, "svn:entry:") {
				delete(props, k)
			}
		}
		if q.kind == "" {
			u = q.root
		} else {
			u += fmt.Sprintf("/%d", q.rev)
		}
		u += "/" + publicURI(name)
		collection = d.Kind == svn.NodeDir && q.kind != "ver"
		if collection {
			if name == q.name && q.r.Header.Get(davxml.Depth) == "1" {
				children, _, _, e = q.GetDir(q.ctx, name, q.rev, svn.DirentKind)
				if e != nil {
					return nil, e
				}
			}
			u = strings.TrimSuffix(u, "/") + "/"
			live("resourcetype", "<D:collection/>")
			live("getcontenttype", q.indexType())
		} else {
			live("resourcetype", "")
			length := fmt.Sprint(d.Size)
			if d.Kind == svn.NodeDir {
				length = "###error###"
				children = nil
			}
			live("getcontentlength", length)
			typ := string(props["svn:mime-type"])
			if typ == "" {
				typ = xmlType
				if strings.HasPrefix(q.r.UserAgent(), "SVN/") {
					typ = "text/plain"
				}
			}
			live("getcontenttype", escape(typ))
		}
		if q.kind == "ver" {
			u = bln
			d.Kind = svn.NodeFile
		} else {
			live("checked-in", href(fmt.Sprintf("%s/!svn/ver/%d/%s", q.root, stable, uri(name))))
			live("version-controlled-configuration", href(q.root+"/!svn/vcc/default"))
			vendor("baseline-relative-path", escape(name))
			// liveprops.c:765 returns presence, not the count, since 1.9.
			if len(props) > 0 {
				vendor("deadprop-count", "1")
			} else {
				vendor("deadprop-count", "0")
			}
		}
		live("getetag", escape(etag(d, name)))
		live("version-name", fmt.Sprint(d.CreatedRev))
		if d.Size >= 0 {
			for _, kind := range []svn.ChecksumKind{svn.ChecksumMD5, svn.ChecksumSHA1} {
				sum, e := q.FileChecksum(q.ctx, name, q.rev, kind)
				if e != nil {
					return nil, e
				}
				if sum != nil {
					vendor(kind.String()+"-checksum", sum.Hex())
				}
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(props)) {
		wire := davxml.WireName(k)
		a, v := encoded(props[k], "V:")
		add(wire.Space, wire.Local, a, v)
	}
	if d != nil || props != nil {
		if d == nil {
			date, author = string(props["svn:date"]), string(props["svn:author"])
		}
		if date != "" {
			live("creationdate", escape(date))
			if t, e := svn.ParseDate(strings.TrimSpace(date)); e == nil {
				live("getlastmodified", t.UTC().Format(http.TimeFormat))
			}
		}
		if author != "" {
			live("creator-displayname", escape(author))
		}
	}
	vendor("repository-uuid", escape(q.uuid))
	if !collection {
		live("supportedlock", "<D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>")
	}
	var lockXML string
	if d != nil && d.Kind == svn.NodeFile && (f.Prop == nil || slices.ContainsFunc(f.Prop.Items, func(i element) bool { return i.XMLName == (xml.Name{Space: davxml.DAV, Local: "lockdiscovery"}) })) {
		lock, err := q.GetLock(q.ctx, name)
		if err != nil {
			return nil, err
		}
		if lock != nil {
			q.w.Header().Set(davxml.CreationDate, svn.FormatDate(lock.CreationDate))
			q.w.Header().Set(davxml.LockOwner, lock.Owner)
			timeout := "Infinite"
			if !lock.ExpirationDate.IsZero() {
				timeout = fmt.Sprintf("Second-%d", max(0, int(time.Until(lock.ExpirationDate).Seconds())))
			}
			owner := ""
			if lock.Comment != "" {
				owner = "<D:owner>" + escape(lock.Comment) + "</D:owner>"
			}
			lockXML = "<D:activelock><D:locktype><D:write/></D:locktype><D:lockscope><D:exclusive/></D:lockscope><D:depth>0</D:depth>" + owner + "<D:timeout>" + timeout + "</D:timeout><D:locktoken>" + href(lock.Token) + "</D:locktoken></D:activelock>"
		}
	}
	live("lockdiscovery", lockXML)
	if f.Prop == nil && d != nil && !collection && q.kind != "ver" {
		if typ := mappedType(name); typ != "" {
			live("getcontenttype", typ)
		}
	}
	if f.Prop != nil {
		for _, el := range f.Prop.Items {
			n := el.XMLName
			if !seen[n] {
				fmt.Fprintf(&missing, `<%s xmlns="%s"/>`, n.Local, escape(n.Space))
			}
		}
	}
	b.WriteString("<D:response>" + href(u))
	for _, s := range []struct{ props, status string }{{ok.String(), "200 OK"}, {missing.String(), "404 Not Found"}} {
		if s.props != "" {
			fmt.Fprintf(b, "<D:propstat><D:prop>%s</D:prop><D:status>HTTP/1.1 %s</D:status></D:propstat>", s.props, s.status)
		}
	}
	b.WriteString("</D:response>")
	return children, nil
}
