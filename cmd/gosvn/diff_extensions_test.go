package main

import (
	"bytes"
	"testing"
)

func TestDiffExtensions(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"-uwbU08", "-b -w -U 8", "--unified --ignore-space-change --ignore-all-space --context=8", "-wb --context 8 --"} {
		o, err := diffExtensions(value)
		if err != nil || !o.IgnoreAllSpace || !o.IgnoreSpaceChange || !o.ContextSet || o.ContextLines != 8 {
			t.Errorf("%q: %+v, %v", value, o, err)
		}
	}
	if o, err := diffExtensions("-U1 -U-1"); err != nil || o.ContextSet {
		t.Errorf("negative context should reset the default: %+v, %v", o, err)
	}
}

func TestDiffExtensionDiagnostics(t *testing.T) {
	t.Parallel()
	const prefix = "gosvn: E200016: Error in options to internal diff\ngosvn: E200016: "
	for _, tc := range []struct{ value, want string }{
		{"--bad", prefix + "invalid option: --bad\n\n"},
		{"-wz", prefix + "invalid option character: z\n\n"},
		{"-U", prefix + "missing argument: U\n\n"},
		{"--context", prefix + "missing argument: --context\n\n"},
		{"--unified=2", prefix + "erroneous argument: --unified=2\n\n"},
		{"-- extra", "gosvn: E200016: Invalid argument 'extra' in diff options\n"},
		{"-Ufoo", "gosvn: E200004: Could not convert 'foo' into a number\n"},
		{"--context=2147483648", "gosvn: E200004: Number '2147483648' is out of range '[-2147483648, 2147483647]'\n"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), []string{"blame", "-x", tc.value, "missing"}, nil, &stdout, &stderr)
		if code != 1 || stdout.Len() != 0 || stderr.String() != tc.want {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.value, code, stdout.String(), stderr.String())
		}
	}
}
