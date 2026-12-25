// Package cacheflags shares svnserve's FSFS options between both servers.
package cacheflags

import (
	"flag"
	"fmt"
	"strconv"

	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/fs/fsfs"
)

// Register registers svnserve's FSFS cache flags and returns a builder for the
// configured *fsfs.Cache to call after parsing the flags.
func Register(f *flag.FlagSet) func() *fsfs.Cache {
	c := fsfs.DefaultCacheConfig()
	if f == nil {
		return func() *fsfs.Cache { return fsfs.NewCache(c) }
	}
	for _, name := range [...]string{"M", "memory-cache-size"} {
		f.Func(name, "FSFS cache size in MiB (default 16)", func(s string) error {
			// 31-bit unsigned ensures the MiB value fits in positive int on 32-bit platforms.
			n, err := strconv.ParseUint(s, 10, 31)
			if err != nil {
				return fmt.Errorf("parse cache size: %w", err)
			}
			c.Size = int(n)
			return nil
		})
	}
	// svnserve.c:939-956: only an affirmative word enables a feature.
	boolFlags := [...]struct {
		name string
		dst  *bool
	}{
		{"cache-txdeltas", &c.TxDeltas},
		{"cache-fulltexts", &c.Fulltexts},
		{"cache-revprops", &c.RevProps},
		{"cache-nodeprops", &c.NodeProps},
		{"block-read", &c.BlockRead},
	}
	for _, bf := range boolFlags {
		dst := bf.dst
		f.Func(bf.name, "FSFS "+bf.name+" (yes/no)", func(s string) error {
			*dst, _ = config.ParseBool(s, false)
			return nil
		})
	}
	return func() *fsfs.Cache { return fsfs.NewCache(c) }
}
