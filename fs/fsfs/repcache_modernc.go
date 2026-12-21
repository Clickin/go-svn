//go:build !gosvn_no_modernc

package fsfs

// Register the default pure-Go SQLite driver for db/rep-cache.db unless built
// with -tags gosvn_no_modernc.
import _ "modernc.org/sqlite"
