package ra

import (
	"errors"
	"net"
	"runtime"
	"strings"
	"syscall"

	"github.com/otuschhoff/go-svn/svn"
)

const (
	// APR_OS_START_SYSERR and APR_OS_START_EAIERR from apr_errno.h.
	aprOSStartSysErr = 720000
	aprOSStartEAIErr = 670000
	eaiNonameLinux   = 2
	eaiNonameBSD     = 8
	wsaHostNotFound  = 11001
)

// DialError gives a failed connection the code that APR reports for it, with message, or with unknownHost when the name
// does not resolve. Other errors yield nil.
func DialError(err error, message, unknownHost string) error {
	if dns, ok := errors.AsType[*net.DNSError](err); ok && dns.IsNotFound {
		code := aprOSStartEAIErr + eaiNonameLinux
		switch runtime.GOOS {
		case "windows":
			code = aprOSStartSysErr + wsaHostNotFound
		case "darwin", "freebsd", "netbsd", "openbsd":
			code = aprOSStartEAIErr + eaiNonameBSD
		}
		return svn.Wrap(svn.Code(code), unknownHost, err)
	}
	errno, ok := errors.AsType[syscall.Errno](err)
	if !ok || errno == 0 {
		return nil
	}
	code, text := int(errno), errno.Error()
	if runtime.GOOS == "windows" {
		code += aprOSStartSysErr
	}
	if text != "" {
		text = strings.ToUpper(text[:1]) + text[1:]
		message = message + ": " + text
	}
	return svn.Wrap(svn.Code(code), message, err) //nolint:gosec // system error numbers are small
}
