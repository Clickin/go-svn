package ralocal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/internal/svnutf"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

type Session struct {
	repository     *repos.Repository
	rootURL        string
	url            string
	base           string
	authz          AuthzFunc
	credentials    *auth.Baton
	ownsRepository bool
}

func init() { ra.Register("file", open) }

// NewSession returns a session over an already opened repository. rootURL is the URL clients use for the
// repository root and sessionURL must equal rootURL or be below it. The session does not take ownership of
// repository; Close does not close it.
func NewSession(repository *repos.Repository, rootURL, sessionURL string) (*Session, error) {
	return newSessionWithContext(context.Background(), repository, rootURL, sessionURL)
}

func newSessionWithContext(ctx context.Context, repository *repos.Repository, rootURL, sessionURL string) (*Session, error) {
	if repository == nil {
		return nil, svn.ErrIncorrectParams
	}
	session := &Session{repository: repository, rootURL: strings.TrimSuffix(rootURL, "/")}
	if err := session.Reparent(ctx, sessionURL); err != nil {
		return nil, err
	}
	return session, nil
}

func open(ctx context.Context, parsed *url.URL, callbacks *ra.Callbacks) (ra.Session, string, error) {
	if parsed.Host != "" && (!strings.EqualFold(parsed.Hostname(), "localhost") || parsed.Port() != "") {
		return nil, "", fmt.Errorf("%w: file URL host %q", svn.ErrRAIllegalURL, parsed.Host)
	}
	decodedPath, err := url.PathUnescape(parsed.EscapedPath())
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid escaped file URL path", svn.ErrRAIllegalURL)
	}
	localPath := localFilePath(decodedPath, runtime.GOOS)
	repositoryPath, base, err := findRepository(localPath)
	if err != nil {
		return nil, "", err
	}
	repository, err := repos.Open(ctx, repositoryPath)
	if err != nil {
		return nil, "", err
	}
	// libsvn_ra_local/split_url.c asserts mergeinfo for file:// clients.
	repository = repository.WithClientCapabilities([]string{string(ra.CapabilityMergeinfo)})
	rootURL := fileURL(repositoryPath)
	base = filepath.ToSlash(base)
	session, err := newSessionWithContext(ctx, repository, rootURL, rootURL+"/"+svnpath.URIEncode(base))
	if err != nil {
		_ = repository.Close()
		return nil, "", err
	}
	if callbacks != nil {
		session.credentials = &callbacks.Auth
	}
	session.ownsRepository = true
	// Historically file sessions expose the decoded child path in their URL.
	if base != "" && !strings.ContainsAny(base, "#?") {
		session.url = rootURL + "/" + base
	}
	return session, session.URL(), nil
}

// SetUser sets the authenticated identity for subsequent writes, bypassing
// username callbacks. An empty name explicitly selects anonymous access.
func (session *Session) SetUser(name string) {
	session.repository = session.repository.WithUser(name)
	session.credentials = nil
}

// Ported from libsvn_ra_local/ra_plugin.c: get_username.
func (session *Session) getUsername(ctx context.Context) error {
	if session.credentials == nil {
		return nil
	}
	uuid, err := session.UUID(ctx)
	if err != nil {
		return err
	}
	creds, err := session.credentials.GetCredentials(ctx, auth.Username, uuid, "")
	if errors.Is(err, svn.ErrAuthnNoProvider) || errors.Is(err, svn.ErrAuthnProvidersExhausted) {
		session.credentials = nil
		return nil
	}
	if err != nil {
		return err
	}
	session.credentials.Accepted(ctx, creds)
	session.SetUser(creds.Username)
	return nil
}

func localFilePath(decodedPath, goos string) string {
	if goos == "windows" && len(decodedPath) >= 3 && decodedPath[0] == '/' && decodedPath[2] == ':' && (decodedPath[1] >= 'A' && decodedPath[1] <= 'Z' || decodedPath[1] >= 'a' && decodedPath[1] <= 'z') {
		decodedPath = decodedPath[1:]
	}
	return filepath.Clean(filepath.FromSlash(decodedPath))
}

func findRepository(start string) (string, string, error) {
	absolute, err := filepath.Abs(start)
	if err != nil {
		return "", "", err
	}
	for candidate := absolute; ; candidate = filepath.Dir(candidate) {
		if info, statErr := os.Stat(filepath.Join(candidate, "db", "fs-type")); statErr == nil && !info.IsDir() {
			base, err := filepath.Rel(candidate, absolute)
			if err != nil {
				return "", "", err
			}
			if base == "." {
				base = ""
			}
			return candidate, base, nil
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return "", "", fmt.Errorf("%w: %s is not inside a repository", svn.ErrRALocalReposNotFound, start)
		}
	}
}

func fileURL(localPath string) string {
	path := filepath.ToSlash(localPath)
	if len(path) >= 2 && path[1] == ':' && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func (session *Session) URL() string { return session.url }

func (session *Session) Reparent(ctx context.Context, rawURL string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base, ok := relativeURL(session.rootURL, rawURL)
	if !ok {
		return fmt.Errorf("%w: %q", svn.ErrRAIllegalURL, rawURL)
	}
	session.url = strings.TrimSuffix(rawURL, "/")
	session.base = base
	return nil
}

func (session *Session) RepositoryRoot(context.Context) (string, error) { return session.rootURL, nil }

func (session *Session) UUID(ctx context.Context) (string, error) {
	return session.repository.UUID(ctx)
}

func (*Session) HasCapability(_ context.Context, capability ra.Capability) (bool, error) {
	switch capability {
	case ra.CapabilityAtomicRevprops, ra.CapabilityCommitRevprops, ra.CapabilityDepth, ra.CapabilityLogRevprops, ra.CapabilityMergeinfo, ra.CapabilityPartialReplay, ra.CapabilityInheritedProps:
		return true, nil
	default:
		return false, nil
	}
}

func (session *Session) LatestRevision(ctx context.Context) (svn.Revnum, error) {
	return session.repository.Youngest(ctx)
}

func (session *Session) DatedRevision(ctx context.Context, date time.Time) (svn.Revnum, error) {
	return session.repository.DatedRevision(ctx, date)
}

func (session *Session) history() *repos.Repository {
	if session.authz == nil {
		return session.repository
	}
	return session.repository.WithHistoryAuthz(session.canRead)
}

func (session *Session) RevProps(ctx context.Context, revision svn.Revnum) (svn.Props, error) {
	resolved, err := session.repository.ResolveRevision(ctx, revision)
	if err != nil {
		return nil, err
	}
	return session.history().RevisionProps(ctx, resolved)
}

func (session *Session) RevProp(ctx context.Context, revision svn.Revnum, name string) ([]byte, bool, error) {
	props, err := session.RevProps(ctx, revision)
	if err != nil {
		return nil, false, err
	}
	value, found := props[name]
	return value, found, nil
}

func (session *Session) ChangeRevProp(ctx context.Context, revision svn.Revnum, name string, value, oldValue []byte, dontCare bool) error {
	// Ported from subversion/svnserve/serve.c (1.15.0): do_change_rev_prop.
	if session.authz != nil {
		ok, err := session.authz(ctx, "", true, false)
		if err != nil {
			return err
		}
		if !ok {
			return svn.ErrRANotAuthorized
		}
	}
	resolved, err := session.repository.ResolveRevision(ctx, revision)
	if err != nil {
		return err
	}
	if err := session.getUsername(ctx); err != nil {
		return err
	}
	return session.history().ChangeRevisionProp(ctx, resolved, name, value, oldValue, dontCare)
}

// Ported from subversion/svnserve/serve.c (1.15.0): check_path.
func (session *Session) CheckPath(ctx context.Context, name string, revision svn.Revnum) (svn.NodeKind, error) {
	fullPath := session.join(name)
	root, _, err := session.readRoot(ctx, fullPath, revision)
	if err != nil {
		return svn.NodeUnknown, err
	}
	return root.CheckPath(ctx, fullPath)
}

// Ported from subversion/svnserve/serve.c (1.15.0): stat_cmd.
// Ported from subversion/libsvn_repos/list.c (1.15.0): svn_repos_stat, fill_dirent.
func (session *Session) Stat(ctx context.Context, name string, revision svn.Revnum) (*svn.Dirent, error) {
	fullPath := session.join(name)
	root, _, err := session.readRoot(ctx, fullPath, revision)
	if err != nil {
		return nil, err
	}
	entry, err := session.repository.Dirent(ctx, root, fullPath, svn.DirentAll)
	if entry != nil {
		entry.Path = "" // stat_cmd sends no name.
		if entry.Kind == svn.NodeDir {
			entry.Size = -1
		}
	}
	return entry, err
}

// Ported from subversion/libsvn_ra_local/ra_plugin.c (1.15.0): get_file.
func (session *Session) GetFile(ctx context.Context, name string, revision svn.Revnum, destination io.Writer, wantProps bool) (svn.Revnum, svn.Props, error) {
	fullPath := session.join(name)
	root, resolved, err := session.readRoot(ctx, fullPath, revision)
	if err != nil {
		return svn.InvalidRevnum, nil, err
	}
	kind, err := root.CheckPath(ctx, fullPath)
	if err != nil {
		return svn.InvalidRevnum, nil, err
	}
	if kind == svn.NodeNone {
		return svn.InvalidRevnum, nil, svn.NewError(svn.ErrFSNotFound, fmt.Sprintf("File not found: revision %d, path '/%s'", resolved, fullPath))
	}
	if kind != svn.NodeFile {
		return svn.InvalidRevnum, nil, svn.NewError(svn.ErrFSNotFile, fmt.Sprintf("'%s' is not a file", "/"+fullPath))
	}
	if destination != nil {
		if err := root.FileContents(ctx, fullPath, destination); err != nil {
			return svn.InvalidRevnum, nil, err
		}
	}
	var props svn.Props
	if wantProps {
		props, err = session.entryProps(ctx, root, fullPath)
	}
	return resolved, props, err
}

// Ported from subversion/svnserve/serve.c (1.15.0): get_dir.
func (session *Session) GetDir(ctx context.Context, name string, revision svn.Revnum, fields svn.DirentFields) ([]svn.Dirent, svn.Revnum, svn.Props, error) {
	fullPath := session.join(name)
	root, resolved, err := session.readRoot(ctx, fullPath, revision)
	if err != nil {
		return nil, svn.InvalidRevnum, nil, err
	}
	children, err := root.DirEntries(ctx, fullPath)
	if errors.Is(err, svn.ErrFSNotDirectory) {
		err = session.notDirectory(ctx, root, fullPath, resolved)
	}
	if err != nil {
		return nil, svn.InvalidRevnum, nil, err
	}
	entries := make([]svn.Dirent, 0, len(children))
	for _, child := range children {
		childPath := path.Join(fullPath, child.Name)
		if !session.lookupRead(ctx, childPath) {
			continue
		}
		entry, err := session.repository.Dirent(ctx, root, childPath, fields)
		if err != nil {
			return nil, svn.InvalidRevnum, nil, err
		}
		entry.Path = child.Name
		entries = append(entries, *entry)
	}
	props, err := session.entryProps(ctx, root, fullPath)
	return entries, resolved, props, err
}

// Ported from subversion/svnserve/serve.c (1.15.0): list.
// Ported from subversion/libsvn_ra_local/ra_plugin.c (1.15.0): svn_ra_local__list.
// Ported from subversion/libsvn_repos/list.c (1.15.0): svn_repos_list, do_list.
func (session *Session) List(ctx context.Context, name string, revision svn.Revnum, patterns []string, depth svn.Depth, fields svn.DirentFields, handler func(string, *svn.Dirent) error) error {
	start := session.join(name)
	root, _, err := session.readRoot(ctx, start, revision)
	if err != nil {
		return err
	}
	if depth < svn.DepthEmpty {
		return svn.ErrReposBadArgs
	}
	allowed, err := session.canRead(ctx, "/"+start)
	if err != nil || !allowed {
		return err
	}
	kind, err := root.CheckPath(ctx, start)
	if err != nil {
		return err
	}
	if kind == svn.NodeNone {
		return svn.NewError(svn.ErrFSNotFound, name)
	}
	if patterns != nil && len(patterns) == 0 {
		return nil
	}
	// Ported from subversion/libsvn_repos/list.c (1.15.0): report_dirent, fill_dirent.
	var walk func(string, svn.NodeKind, svn.Depth) error
	walk = func(fullPath string, kind svn.NodeKind, depth svn.Depth) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := "/" + fullPath
		match := svnutf.Matches(patterns, name)
		if !match && kind == svn.NodeFile {
			return nil
		}
		if fullPath != start {
			allowed, err := session.canRead(ctx, name)
			if err != nil || !allowed {
				return err
			}
		}
		if match {
			entry := &svn.Dirent{Kind: kind}
			if fields&^svn.DirentKind != 0 {
				var err error
				entry, err = session.repository.Dirent(ctx, root, fullPath, svn.DirentAll)
				if err != nil {
					return err
				}
				if kind == svn.NodeDir {
					entry.Size = -1
				}
			}
			entry.Path = name
			if err := handler(name, entry); err != nil {
				return err
			}
		}
		if kind != svn.NodeDir || depth == svn.DepthEmpty {
			return nil
		}
		children, err := root.DirEntries(ctx, fullPath)
		if err != nil {
			return err
		}
		childDepth := svn.DepthEmpty
		if depth == svn.DepthInfinity {
			childDepth = depth
		}
		for _, child := range children {
			if depth == svn.DepthFiles && child.Kind == svn.NodeDir {
				continue
			}
			if err := walk(path.Join(fullPath, child.Name), child.Kind, childDepth); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(start, kind, depth)
}

func (session *Session) Log(ctx context.Context, options ra.LogOptions, handler func(*svn.LogEntry) error) error {
	options.Paths = session.paths(options.Paths)
	return session.history().Log(ctx, options, handler)
}

func (session *Session) GetLocations(ctx context.Context, name string, peg svn.Revnum, revisions []svn.Revnum) (map[svn.Revnum]string, error) {
	return session.history().GetLocations(ctx, session.join(name), peg, revisions)
}

func (session *Session) GetLocationSegments(ctx context.Context, name string, peg, start, end svn.Revnum, handler func(ra.LocationSegment) error) error {
	latest, err := session.LatestRevision(ctx)
	if err != nil {
		return err
	}
	start = resolve(start, resolve(peg, latest))
	end = resolve(end, 0)
	return session.history().GetLocationSegments(ctx, session.join(name), resolve(peg, latest), start, end, handler)
}

// Ported from subversion/libsvn_repos/rev_hunt.c (1.15.0): svn_repos_get_file_revs2.
func (session *Session) GetFileRevs(ctx context.Context, name string, start, end svn.Revnum, includeMerged bool, handler ra.FileRevHandler) error {
	latest, err := session.LatestRevision(ctx)
	if err != nil {
		return err
	}
	start, end = resolve(start, latest), resolve(end, latest)
	if includeMerged && start > end {
		return fmt.Errorf("%w: reverse merged file revisions", svn.ErrUnsupportedFeature)
	}
	points, err := session.interestingFileRevisions(ctx, session.join(name), start, end, false)
	if err != nil {
		return err
	}
	// svn_repos_get_file_revs2 asserts a nonempty forward mainline.
	if start <= end && len(points) == 0 && session.authz != nil {
		return svn.ErrAssertionFail
	}
	if includeMerged {
		points, err = session.addMergedFileRevisions(ctx, points, start)
		if err != nil {
			return err
		}
	}
	return session.sendFileRevisions(ctx, points, includeMerged, handler)
}

type fileRevisionPoint struct {
	path     string
	revision svn.Revnum
	merged   bool
}

// Ported from subversion/libsvn_repos/rev_hunt.c (1.15.0): find_interesting_revisions.
func (session *Session) interestingFileRevisions(ctx context.Context, nodePath string, start, end svn.Revnum, merged bool) ([]fileRevisionPoint, error) {
	high, low := max(start, end), min(start, end)
	root, _, err := session.repository.Root(ctx, high)
	if err != nil {
		return nil, err
	}
	kind, err := root.CheckPath(ctx, nodePath)
	if err != nil {
		return nil, err
	}
	if kind != svn.NodeFile {
		if merged {
			return nil, nil
		}
		return nil, svn.NewError(svn.ErrFSNotFile, fmt.Sprintf("'/%s' is not a file", nodePath))
	}
	history, err := root.NodeHistory(ctx, nodePath, true)
	if err != nil {
		return nil, err
	}
	points := make([]fileRevisionPoint, 0, len(history))
	for _, item := range history {
		ok, err := session.canRead(ctx, "/"+clean(item.Path))
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		points = append(points, fileRevisionPoint{path: item.Path, revision: item.Revision, merged: merged})
		if item.Revision <= low {
			break
		}
	}
	if start <= end && !merged {
		slices.Reverse(points)
	}
	return points, nil
}

// Ported from subversion/libsvn_repos/rev_hunt.c (1.15.0): find_merged_revisions.
func (session *Session) addMergedFileRevisions(ctx context.Context, mainline []fileRevisionPoint, start svn.Revnum) ([]fileRevisionPoint, error) {
	// Walk newest first: encountering a known path-revision ends that history.
	result := mainline
	slices.Reverse(result)
	seen := make(map[fs.HistoryEntry]bool)
	for _, point := range result {
		seen[fs.HistoryEntry{Path: point.path, Revision: point.revision}] = true
	}
	for offset := 0; offset < len(result); offset++ {
		point := result[offset]
		changes, err := session.repository.MergeinfoChanges(ctx, point.revision, []string{point.path})
		if err != nil {
			return nil, err
		}
		for source, ranges := range changes {
			for _, item := range ranges {
				if item.End < start {
					continue
				}
				merged, err := session.interestingFileRevisions(ctx, source, item.Start, item.End, true)
				if err != nil {
					return nil, err
				}
				for _, candidate := range merged {
					key := fs.HistoryEntry{Path: candidate.path, Revision: candidate.revision}
					if seen[key] {
						break
					}
					seen[key] = true
					result = append(result, candidate)
				}
			}
		}
	}
	sort.SliceStable(result, func(first, second int) bool {
		if result[first].revision == result[second].revision {
			return !result[first].merged && result[second].merged
		}
		return result[first].revision < result[second].revision
	})
	return result, nil
}

// Ported from subversion/libsvn_repos/rev_hunt.c (1.15.0): send_path_revision.
func (session *Session) sendFileRevisions(ctx context.Context, points []fileRevisionPoint, includeMerged bool, handler ra.FileRevHandler) error {
	var previousPath string
	var previousChecksum *svn.Checksum
	previousProps := make(svn.Props)
	var previousFile *os.File
	defer func() { closeTemporaryFile(previousFile) }()
	for _, point := range points {
		root, _, err := session.repository.Root(ctx, point.revision)
		if err != nil {
			return err
		}
		checksum, err := root.FileChecksum(ctx, point.path, svn.ChecksumMD5)
		if err != nil {
			return err
		}
		props, err := root.NodeProps(ctx, point.path)
		if err != nil {
			return err
		}
		textChanged := previousChecksum == nil || !previousChecksum.Equal(*checksum) || includeMerged && previousPath != point.path
		previousPath = point.path
		var currentFile *os.File
		var deltaReader delta.WindowReader
		if textChanged {
			currentFile, err = rootToTemporaryFile(ctx, root, point.path)
			if err != nil {
				return err
			}
			if previousFile != nil {
				_, err = previousFile.Seek(0, io.SeekStart)
			}
			if err == nil {
				var source io.Reader
				if previousFile != nil {
					source = previousFile
				}
				deltaReader = delta.NewTxDeltaStream(source, currentFile)
			}
			if err != nil {
				closeTemporaryFile(currentFile)
				return err
			}
		}
		revprops, err := session.repository.RevisionProps(ctx, point.revision)
		if err != nil {
			closeTemporaryFile(currentFile)
			return err
		}
		fileRevision := ra.FileRevision{Path: point.path, Revision: point.revision, RevProps: revprops, PropDiffs: propertyDiff(previousProps, props), Merged: point.merged, Delta: deltaReader}
		if err := handler(ctx, fileRevision); err != nil {
			closeTemporaryFile(currentFile)
			return err
		}
		if textChanged {
			closeTemporaryFile(previousFile)
			previousFile = currentFile
			copy := *checksum
			previousChecksum = &copy
		}
		previousProps = props.Clone()
	}
	return nil
}

func rootToTemporaryFile(ctx context.Context, root fs.Root, nodePath string) (*os.File, error) {
	file, err := os.CreateTemp("", "go-svn-file-rev-*")
	if err != nil {
		return nil, err
	}
	if err := root.FileContents(ctx, nodePath, file); err != nil {
		closeTemporaryFile(file)
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		closeTemporaryFile(file)
		return nil, err
	}
	return file, nil
}

func closeTemporaryFile(file *os.File) {
	if file != nil {
		name := file.Name()
		_ = file.Close()
		_ = os.Remove(name)
	}
}

func propertyDiff(previous, current svn.Props) svn.Props {
	result := make(svn.Props)
	for name, value := range current {
		if !bytes.Equal(previous[name], value) {
			result[name] = append([]byte(nil), value...)
		}
	}
	for name := range previous {
		if _, found := current[name]; !found {
			result[name] = nil
		}
	}
	return result
}

// Ported from subversion/svnserve/serve.c (1.15.0): get_deleted_rev.
// No path check; the protocol represents an invalid revision with an error.
func (session *Session) GetDeletedRev(ctx context.Context, name string, peg, end svn.Revnum) (svn.Revnum, error) {
	return session.repository.GetDeletedRev(ctx, session.join(name), peg, end)
}

func (session *Session) GetCommitEditor(ctx context.Context, properties svn.Props, lockTokens map[string]string, keepLocks bool, callback func(*ra.CommitInfo) error) (delta.Editor, error) {
	if err := session.requireWrite(ctx, len(lockTokens) > 0); err != nil {
		return nil, err
	}
	tokens := make(map[string]string, len(lockTokens))
	for name, token := range lockTokens {
		target := "/" + session.join(name)
		if !session.lookupWrite(ctx, target) {
			return nil, svn.ErrRANotAuthorized
		}
		tokens[target] = token
	}
	props := make(svn.Props, len(properties)+2)
	maps.Copy(props, properties)
	props["svn:txn-client-compat-version"] = []byte("1.14.5")
	props["svn:txn-user-agent"] = []byte("go-svn/0")
	if !keepLocks && len(tokens) > 0 {
		// ra_plugin.c: deltify_etc releases even unchanged paths, after publication.
		repo, base, targets, done := session.repository, session.base, maps.Clone(lockTokens), callback
		callback = func(info *ra.CommitInfo) error {
			var err error
			if done != nil {
				err = done(info)
			}
			_ = repo.UnlockMany(ctx, base, targets, false, nil)
			return err
		}
	}
	return session.repository.GetCommitEditor(ctx, repos.CommitOptions{
		BasePath: session.base, RepositoryURL: session.rootURL, Properties: props,
		LockTokens: tokens, KeepLocks: true, Callback: callback, Authz: session.authz,
	})
}

func (session *Session) Lock(ctx context.Context, pathRevisions map[string]svn.Revnum, comment string, steal bool, callback ra.LockCallback) error {
	return changeLocks(ctx, session, pathRevisions, true, callback, func(targets map[string]svn.Revnum, report ra.LockCallback) error {
		return session.repository.LockMany(ctx, session.base, targets, "local", comment, steal, report)
	})
}

func (session *Session) Unlock(ctx context.Context, pathTokens map[string]string, breakLock bool, callback ra.LockCallback) error {
	return changeLocks(ctx, session, pathTokens, !breakLock, callback, func(targets map[string]string, report ra.LockCallback) error {
		return session.repository.UnlockMany(ctx, session.base, targets, breakLock, report)
	})
}

func (s *Session) Close() error {
	if s.ownsRepository {
		return s.repository.Close()
	}
	return nil
}

func (session *Session) join(name string) string { return clean(path.Join(session.base, name)) }

func (session *Session) paths(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = session.join(value)
	}
	return result
}

func clean(value string) string {
	return strings.Trim(strings.TrimPrefix(path.Clean("/"+value), "/"), "/")
}

func resolve(value, fallback svn.Revnum) svn.Revnum {
	if value.IsValid() {
		return value
	}
	return fallback
}

func relativeURL(root, raw string) (string, bool) {
	rel, ok := svnpath.URISkipAncestor(root, raw)
	// Reject parent components rather than letting clean silently resolve them.
	if !ok || strings.ContainsRune(rel, 0) || clean(rel) != rel {
		return "", false
	}
	return rel, true
}

var _ ra.Session = (*Session)(nil)
