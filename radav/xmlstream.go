package radav

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/radav/davxml"
	"github.com/otuschhoff/go-svn/svn"
)

func responseError(response *http.Response) error {
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		location, err := response.Location()
		if err != nil {
			return svn.NewError(svn.ErrRADAVResponseHeaderBadness, "Invalid or missing Location header on redirect response")
		}
		location.User = nil
		how := "temporarily"
		if response.StatusCode == http.StatusMovedPermanently {
			how = "permanently"
		}
		return svn.NewError(svn.ErrRASessionURLMismatch, fmt.Sprintf("Repository moved %s to '%s'", how, location))
	}
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	code := statusCode(response.StatusCode)
	message := strings.TrimSpace(string(data))
	if strings.HasPrefix(message, "<") || strings.HasPrefix(response.Header.Get("Content-Type"), "text/html") {
		message = ""
	}
	if message == "" && response.Request != nil && response.Request.URL != nil {
		path := response.Request.URL.Path
		switch response.StatusCode {
		case http.StatusForbidden:
			message = fmt.Sprintf("Access to '%s' forbidden", path)
		case http.StatusLocked:
			message = fmt.Sprintf("'%s': no lock token available", path)
		case http.StatusNotFound:
			message = fmt.Sprintf("'%s' path not found", path)
		}
	}
	var parsed davxml.Error
	if xml.Unmarshal(data, &parsed) == nil && strings.TrimSpace(parsed.Human.Text) != "" {
		message = strings.TrimSpace(parsed.Human.Text)
		if number, err := strconv.ParseUint(parsed.Human.Code, 10, 32); err == nil {
			code = svn.Code(number)
		}
	}
	if message == "" {
		message = response.Status
	}
	return &svn.Error{Code: code, Message: message}
}

func statusCode(status int) svn.Code {
	switch status {
	case http.StatusForbidden:
		return svn.ErrRADAVForbidden
	case http.StatusUnauthorized:
		return svn.ErrRANotAuthorized
	case http.StatusNotFound:
		// libsvn_ra_serf/util.c:1868; a DAV errcode still takes precedence.
		return svn.ErrFSNotFound
	case http.StatusLocked:
		return svn.ErrFSNoLockToken
	case http.StatusPreconditionFailed:
		return svn.ErrRADAVPreconditionFailed
	case http.StatusMethodNotAllowed:
		return svn.ErrRADAVMethodNotAllowed
	default:
		return svn.ErrRADAVRequestFailed
	}
}

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: %s", svn.ErrRADAVMalformedData, fmt.Sprintf(format, args...))
}
