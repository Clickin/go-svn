package ralocal

import (
	"context"
	"errors"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestAuthzReports(t *testing.T) {
	s := historyFixture(t)
	failure := errors.New("authz failure")
	for _, tc := range []struct {
		name string
		read AuthzFunc
	}{
		{"allowed", func(context.Context, string, bool, bool) (bool, error) { return true, nil }},
		{"partial", s.authz}, // r1 adds /target and /secret; only /target is readable.
		{"denied", func(context.Context, string, bool, bool) (bool, error) { return false, nil }},
		{"error", func(context.Context, string, bool, bool) (bool, error) { return false, failure }},
	} {
		s.SetAuthz(tc.read)
		for _, method := range []string{"DoUpdate", "DoSwitch", "DoStatus", "DoDiff", "Replay", "ReplayRange"} {
			t.Run(tc.name+"/"+method, func(t *testing.T) {
				replay := method == "Replay" || method == "ReplayRange"
				var want error
				switch {
				case tc.name == "error":
					want = failure
				case tc.name == "denied" && method == "DoUpdate":
					want = svn.ErrRANotAuthorized
				case tc.name == "denied" && !replay:
					want = svn.ErrAuthzRootUnreadable
				}
				e := delta.NewTreeBuilder()
				checkProps := func(p svn.Props) {
					if (p["svn:log"] != nil) != (tc.name == "allowed") || (p["svn:author"] != nil) != (tc.name != "denied") {
						t.Errorf("unexpected revprops: %v", p)
					}
				}
				err := driveAuthzReport(t.Context(), s, method, e, checkProps)
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
				if err != nil {
					return
				}
				for path, visible := range map[string]bool{"target": tc.name != "denied", "secret": tc.name == "allowed"} {
					n := e.Root().Children[path]
					switch {
					case visible && (n == nil || n.Absent):
						t.Errorf("missing %s", path)
					case !visible && replay && n != nil:
						t.Errorf("replayed %s", path)
					case !visible && !replay && (n == nil || !n.Absent):
						t.Errorf("expected absent-file for %s", path)
					}
				}
			})
		}
	}
}

func driveAuthzReport(ctx context.Context, s *Session, method string, e delta.Editor, checkProps func(svn.Props)) error {
	const depth = svn.DepthInfinity
	var report ra.Reporter
	var err error
	switch method {
	case "DoUpdate":
		report, err = s.DoUpdate(ctx, 1, "", depth, true, false, e)
	case "DoSwitch":
		report, err = s.DoSwitch(ctx, 1, "", depth, s.URL(), true, false, e)
	case "DoStatus":
		report, err = s.DoStatus(ctx, "", 1, depth, e)
	case "DoDiff":
		report, err = s.DoDiff(ctx, 1, "", depth, false, true, s.URL(), e)
	case "Replay":
		return s.Replay(ctx, 1, 0, true, e)
	case "ReplayRange":
		return s.ReplayRange(ctx, 1, 1, 0, true, func(_ svn.Revnum, p svn.Props) (delta.Editor, error) {
			checkProps(p)
			return e, nil
		}, func(_ svn.Revnum, p svn.Props, _ delta.Editor) error { checkProps(p); return nil })
	}
	if err != nil {
		return err
	}
	if err := report.SetPath(ctx, "", 0, depth, true, ""); err != nil {
		return err
	}
	return report.FinishReport(ctx)
}
