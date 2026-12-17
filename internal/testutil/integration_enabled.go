//go:build integration

package testutil

import "os"

const integrationEnabled = true

func init() {
	// Match svntest/main.py:152 before parallel integration tests spawn CLI oracles.
	os.Setenv("LC_ALL", "C")
	os.Setenv("LANG", "C")
}
