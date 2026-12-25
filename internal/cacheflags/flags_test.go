package cacheflags

import (
	"flag"
	"io"
	"testing"
)

func TestRegisterAndParse(t *testing.T) {
	t.Parallel()
	// Nil FlagSet returns a working default builder without panicking.
	if cache := Register(nil)(); cache == nil {
		t.Fatal("Register(nil)() returned nil cache")
	}

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	build := Register(fs)
	args := []string{
		"-M", "32",
		"-cache-txdeltas=yes",
		"-cache-fulltexts=no",
		"-cache-revprops=true",
		"-cache-nodeprops=off",
		"-block-read=on",
	}
	if err := fs.Parse(args); err != nil {
		t.Fatalf("Parse = %v", err)
	}
	if cache := build(); cache == nil {
		t.Fatal("build() returned nil cache")
	}

	// Negative or non-numeric cache size is rejected.
	fsBad := flag.NewFlagSet("bad", flag.ContinueOnError)
	fsBad.SetOutput(io.Discard)
	_ = Register(fsBad)
	if err := fsBad.Parse([]string{"-memory-cache-size=-1"}); err == nil {
		t.Fatal("expected error for negative cache size")
	}
}
