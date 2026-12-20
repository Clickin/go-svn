package repos

import (
	"errors"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestHookNames(t *testing.T) {
	r := Repository{path: t.TempDir()}
	for _, name := range []string{"../outside", "custom", "pre-commit.exe", ""} {
		if _, err := r.RunHook(t.Context(), name, nil, nil); !errors.Is(err, svn.ErrReposBadArgs) {
			t.Errorf("%q: %v", name, err)
		}
	}
}
