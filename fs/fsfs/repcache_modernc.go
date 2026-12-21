//go:build !gosvn_no_modernc

package fsfs

import (
	// Register the default pure-Go SQLite driver for db/rep-cache.db unless built
	// with -tags gosvn_no_modernc.
	_ "modernc.org/sqlite"
)
