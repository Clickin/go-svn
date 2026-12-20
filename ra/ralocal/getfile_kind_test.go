package ralocal

import (
	"errors"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestGetFileDirectory(t *testing.T) {
	s := readFixture(t)
	s.SetAuthz(nil)
	for name, want := range map[string]error{"": svn.ErrFSNotFile, "missing": svn.ErrFSNotFound} {
		if _, _, err := s.GetFile(t.Context(), name, 2, nil, false); !errors.Is(err, want) {
			t.Errorf("%q: %v", name, err)
		}
	}
}
