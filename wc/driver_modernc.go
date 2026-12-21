//go:build !gosvn_no_modernc

package wc

import (
	// Register the default pure-Go SQLite driver for .svn/wc.db unless built
	// with -tags gosvn_no_modernc.
	_ "modernc.org/sqlite"
)
