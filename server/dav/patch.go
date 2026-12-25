package dav

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/radav/davxml"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
)

const (
	propOpSet          = "set"
	propOpRemove       = "remove"
	propAttrEncoding   = "encoding"
	propEncodingBase64 = "base64"

	// mod_dav_svn formats non-200 Multi-Status <D:status> lines with the
	// literal "(status)" placeholder rather than HTTP reason phrases.
	davStatusOK                 = "200 OK"
	davStatusPreconditionFailed = "412 (status)"
	davStatusInternalError      = "500 (status)"

	proppatchFailedMsg = "Could not execute PROPPATCH."

	proppatchHeader = declaration + `<D:multistatus xmlns:D="DAV:" xmlns:S="` + davxml.SVNProp + `" xmlns:C="` + davxml.Custom + `"><D:response>`
)

// deadprops.c:463-561. An absent value is distinct from an empty string.
func (x *element) value() ([]byte, error) {
	if x == nil {
		return nil, nil
	}
	var absent bool
	var encoding string
	for _, a := range x.Attrs {
		switch a.Name.Local {
		case davxml.Absent:
			absent = true
		case propAttrEncoding:
			encoding = a.Value
		}
	}
	// Check absent before encoding regardless of XML attribute order (deadprops.c:475-496).
	if absent {
		return nil, nil
	}
	if encoding != "" {
		if encoding != propEncodingBase64 {
			// mod_dav_svn deadprops.c:493 returns 500 for unknown property encodings.
			return nil, davError{http.StatusInternalServerError, "Unknown property encoding"}
		}
		v, e := base64.StdEncoding.DecodeString(x.Text)
		if e != nil {
			return nil, svn.ErrIncorrectParams
		}
		return v, nil
	}
	return []byte(x.Text), nil
}

type propertyUpdate struct {
	XMLName xml.Name `xml:"DAV: propertyupdate"`
	Ops     []struct {
		XMLName xml.Name
		Prop    struct {
			Items []element `xml:",any"`
		} `xml:"DAV: prop"`
	} `xml:",any"`
}

// propChange sets or, with a nil value, removes a property. cas makes it conditional on old.
type propChange struct {
	name       string
	value, old []byte
	cas        bool
}

func (q *request) patch() error {
	var update propertyUpdate
	if e := q.decodeProperties(&update); e != nil {
		if errors.Is(e, io.EOF) {
			return svn.ErrIncorrectParams
		}
		return e
	}
	changes, e := update.changes()
	if e != nil {
		return e
	}
	status, description := davStatusOK, ""
	for _, c := range changes {
		if err := q.ctx.Err(); err != nil {
			return err
		}
		if rejection := q.rejectChange(c); rejection != "" {
			status, description = davStatusInternalError, rejection
			break
		}
	}
	if description == "" {
		status, description, e = q.applyChanges(changes)
		if e != nil {
			return e
		}
	}
	var u string
	if q.kind == "rev" {
		u = q.root + "/!svn/bln/" + strconv.FormatInt(int64(q.rev), 10)
	} else {
		u = publicURI(q.r.URL.Path)
	}
	b := acquireBuffer()
	defer releaseBuffer(b)
	b.WriteString(proppatchHeader)
	b.WriteString("<D:href>")
	b.WriteString(escape(u))
	b.WriteString("</D:href><D:propstat><D:prop>")
	for _, c := range changes {
		// element.change already validated safePropTag for both c.name and WireName(c.name).Local.
		wire := davxml.WireName(c.name)
		prefix := byte('C')
		if wire.Space == davxml.SVNProp {
			prefix = 'S'
		}
		b.WriteByte('<')
		b.WriteByte(prefix)
		b.WriteByte(':')
		b.WriteString(wire.Local)
		b.WriteString("/>")
	}
	b.WriteString("</D:prop><D:status>HTTP/1.1 ")
	b.WriteString(status)
	b.WriteString("</D:status>")
	if description != "" {
		b.WriteString("<D:responsedescription>\n")
		b.WriteString(escape(description))
		b.WriteString("</D:responsedescription>")
	}
	b.WriteString("</D:propstat></D:response></D:multistatus>")
	q.send(http.StatusMultiStatus, xmlType, b)
	return nil
}

func (u *propertyUpdate) changes() ([]propChange, error) {
	total := 0
	for i := range u.Ops {
		op := &u.Ops[i]
		if op.XMLName.Space != davxml.DAV || op.XMLName.Local != propOpSet && op.XMLName.Local != propOpRemove {
			return nil, svn.ErrIncorrectParams
		}
		total += len(op.Prop.Items)
	}
	if total == 0 {
		return nil, svn.ErrIncorrectParams
	}
	changes := make([]propChange, 0, total)
	for i := range u.Ops {
		op := &u.Ops[i]
		isSet := op.XMLName.Local == propOpSet
		for j := range op.Prop.Items {
			c, e := op.Prop.Items[j].change(isSet)
			if e != nil {
				return nil, e
			}
			changes = append(changes, c)
		}
	}
	return changes, nil
}

func (x *element) change(set bool) (propChange, error) {
	c := propChange{name: davxml.PropertyName(x.XMLName), cas: x.Old != nil}
	// Reject both empty/unsafe property names and smuggled __svn_colon__ names
	// (e.g. <C:svn__svn_colon__1bad> -> "svn:1bad") whose WireName local part
	// ("1bad") would emit invalid <S:1bad/> XML in 207 Multi-Status responses.
	if !safePropTag(c.name) || !safePropTag(davxml.WireName(c.name).Local) {
		return c, svn.ErrIncorrectParams
	}
	var e error
	if set {
		c.value, e = x.value()
		if e != nil {
			return c, e
		}
		if c.value == nil && !c.cas {
			return c, svn.ErrIncorrectParams
		}
	}
	if c.cas {
		c.old, e = x.Old.value()
	}
	return c, e
}

// rejectChange returns the response description for an invalid change, or an empty string.
func (q *request) rejectChange(c propChange) string {
	// deadprops.c:172-182; libsvn_repos/fs-wrap.c:294-339.
	e := repos.ValidateWriteProp(c.name, c.value)
	if e == nil && q.tree != nil && c.name == props.Mergeinfo && c.value != nil {
		if bytes.IndexByte(c.value, 0) >= 0 {
			e = svn.ErrMergeinfoParseError
		} else {
			_, e = mergeinfo.Parse(string(c.value))
		}
	}
	if e == nil && (!q.stub() || c.name != props.Author) {
		return ""
	}
	if code, _ := svn.ErrorCode(e); q.kind == "rev" && code == svn.ErrBadPropertyValue && c.name == props.Date {
		return code.Error()
	}
	return proppatchFailedMsg
}

// applyChanges stops at the first failure without rolling back earlier changes
// in the same request. Failures the client can act on become the returned
// status and description.
func (q *request) applyChanges(changes []propChange) (string, string, error) {
	for _, c := range changes {
		if err := q.ctx.Err(); err != nil {
			return "", "", err
		}
		e := q.applyChange(c)
		if e == nil {
			continue
		}
		// Match mod_dav_svn deadprops.c:770-797 detailed revprop error strings.
		code, _ := svn.ErrorCode(e)
		switch code { //nolint:exhaustive // other errors fail the whole request
		case svn.ErrFSPropBasevalueMismatch:
			return davStatusPreconditionFailed, fmt.Sprintf("revprop '%s' has unexpected value in filesystem", c.name), nil
		case svn.ErrReposHookFailure, svn.ErrReposDisabledFeature:
			return davStatusInternalError, e.Error(), nil
		default:
			return "", "", e
		}
	}
	return davStatusOK, "", nil
}

func (q *request) applyChange(c propChange) error {
	switch {
	case q.kind == "rev":
		if q.Session == nil {
			return svn.ErrIncorrectParams
		}
		// deadprops.c:234-288: only revision properties use the old-value CAS.
		return q.ChangeRevProp(q.ctx, q.rev, c.name, c.value, c.old, !c.cas)
	case q.stub():
		if q.txn == nil {
			return svn.ErrFSNotFound
		}
		return q.txn.ChangeProperty(q.ctx, c.name, c.value)
	default:
		if q.tree == nil {
			return svn.ErrFSNotFound
		}
		return q.tree.ChangeNodeProp(q.ctx, "/"+q.name, c.name, c.value)
	}
}
