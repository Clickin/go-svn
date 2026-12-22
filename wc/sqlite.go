package wc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

// CurrentFormat and MaxFormat specify the supported WC-NG SQLite schema versions.
const (
	CurrentFormat = 31 // Default format for new working copies.
	MaxFormat     = 32

	sqliteErrCorrupt  = 11
	sqliteErrCantOpen = 14
	sqliteErrNotADB   = 26
)

type Options struct {
	AllowNewerFormat bool
	AllowFormat32    bool // Deprecated: format 32 is always supported.
	Callbacks        *ra.Callbacks
	Writable         bool
	// SQLiteDriver selects the database/sql driver name for .svn/wc.db.
	// Empty defaults to "sqlite". Build with -tags gosvn_no_modernc to omit
	// the default modernc.org/sqlite import when supplying your own driver.
	SQLiteDriver string
}

func sqliteDriverName(name string) string {
	if name == "" {
		return "sqlite"
	}
	return name
}

type statement string

const (
	stmtWCROOT statement = `SELECT id, local_abspath FROM WCROOT ORDER BY id LIMIT 1`
	stmtRepos  statement = `SELECT r.id, r.root, r.uuid
		FROM REPOSITORY r JOIN NODES n ON n.repos_id = r.id
		WHERE n.wc_id = ? AND n.local_relpath = '' AND n.op_depth = 0`
)

type Database struct {
	sql        *sql.DB
	path       string
	format     int
	optional   bool
	callbacks  *ra.Callbacks
	wcRoot     string
	wcID       int64
	repository Repository
	statements map[statement]*sql.Stmt
	inherited  map[string][]InheritedProperties
	writable   bool
	mu         sync.Mutex
}

func OpenDatabase(ctx context.Context, databasePath string, options Options) (*Database, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(databasePath)
	if err != nil {
		return nil, err
	}
	mode := "ro"
	if options.Writable {
		mode = "rw"
	}
	dsn := sqliteDSN(absolute, mode)
	handle, err := sql.Open(sqliteDriverName(options.SQLiteDriver), dsn)
	if err != nil {
		return nil, fmt.Errorf("open working copy database: %w", err)
	}
	handle.SetMaxOpenConns(1)
	handle.SetMaxIdleConns(1)
	database := &Database{sql: handle, path: absolute, callbacks: options.Callbacks, statements: make(map[statement]*sql.Stmt), inherited: make(map[string][]InheritedProperties), writable: options.Writable}
	if err := database.initialize(ctx, options); err != nil {
		_ = handle.Close()
		return nil, err
	}
	return database, nil
}

func sqliteDSN(name, mode string) string {
	return sqliteDSNForOS(name, mode, runtime.GOOS)
}

func sqliteDSNForOS(name, mode, goos string) string {
	path := name
	if goos == "windows" {
		path = strings.ReplaceAll(path, `\`, "/")
	} else {
		path = filepath.ToSlash(path)
	}
	if len(path) >= 2 && path[1] == ':' && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=" + mode}).String()
}

func (database *Database) initialize(ctx context.Context, options Options) error {
	pragmas := []string{
		"PRAGMA foreign_keys = OFF",
		"PRAGMA locking_mode = NORMAL",
		"PRAGMA journal_mode = DELETE",
		"PRAGMA synchronous = NORMAL",
		"PRAGMA case_sensitive_like = ON",
		"PRAGMA temp_store = MEMORY",
		"PRAGMA busy_timeout = 10000",
	}
	if !options.Writable {
		pragmas = append(pragmas, "PRAGMA query_only = ON")
	}
	for _, pragma := range pragmas {
		if _, err := database.sql.ExecContext(ctx, pragma); err != nil {
			var sqliteErr interface{ Code() int }
			if errors.As(err, &sqliteErr) {
				switch sqliteErr.Code() & 0xff {
				case sqliteErrCorrupt, sqliteErrCantOpen, sqliteErrNotADB:
					return svn.NewError(svn.ErrWCCorrupt, fmt.Sprintf("The working copy database at '%s' is corrupt", filepath.Dir(filepath.Dir(database.path))))
				}
			}
			return fmt.Errorf("configure working copy database: %w", err)
		}
	}
	if err := database.sql.QueryRowContext(ctx, "PRAGMA user_version").Scan(&database.format); err != nil {
		return fmt.Errorf("read working copy format: %w", err)
	}
	if database.format == 0 {
		return svn.NewError(svn.ErrSQLiteError, "Working copy database has no schema")
	}
	if database.format < CurrentFormat || database.format > MaxFormat && !options.AllowNewerFormat {
		return formatError(filepath.Dir(filepath.Dir(database.path)), database.format)
	}
	return nil
}

func formatError(root string, format int) error {
	if format < 4 {
		return svn.NewError(svn.ErrWCUnsupportedFormat, fmt.Sprintf("Working copy format of '%s' is too old (%d); please check out your working copy again", root, format))
	}
	if format > MaxFormat {
		return svn.NewError(svn.ErrWCUnsupportedFormat, fmt.Sprintf("This client is too old to work with the working copy at\n'%s' (format %d).\nYou need to get a newer Subversion client. For more details, see\n  https://subversion.apache.org/faq.html#working-copy-format-change\n", root, format))
	}
	return svn.NewError(svn.ErrWCUpgradeRequired, fmt.Sprintf("The working copy at '%s'\nis too old (format %d) to work with client version '1.15.0 (r1937767)' (expects format 31 to 32). You need to upgrade the working copy first.\n", root, format))
}

func (database *Database) StorePristine() bool { return !database.optional }

func (database *Database) DatabasePath() string { return database.path }
func (database *Database) Format() int          { return database.format }

func (database *Database) prepare(ctx context.Context, query statement) (*sql.Stmt, error) {
	database.mu.Lock()
	if prepared := database.statements[query]; prepared != nil {
		database.mu.Unlock()
		return prepared, nil
	}
	database.mu.Unlock()

	prepared, err := database.sql.PrepareContext(ctx, string(query))
	if err != nil {
		return nil, err
	}

	database.mu.Lock()
	if existing := database.statements[query]; existing != nil {
		database.mu.Unlock()
		defer func() { _ = prepared.Close() }()
		return existing, nil
	}
	database.statements[query] = prepared
	database.mu.Unlock()
	return prepared, nil
}

func (database *Database) Close() error {
	database.mu.Lock()
	defer database.mu.Unlock()
	var result error
	for query, prepared := range database.statements {
		result = errors.Join(result, prepared.Close())
		delete(database.statements, query)
	}
	return errors.Join(result, database.sql.Close())
}
