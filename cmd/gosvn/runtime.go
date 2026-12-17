package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

const (
	sslNotYetValid = 1 << iota
	sslExpired
	sslCNMismatch
	sslUnknownCA
	sslOther
)

type globalOptions struct {
	quiet          bool
	messageSet     bool
	configDir      string
	configOptions  []string
	username       string
	password       string
	nonInteractive bool
	noAuthCache    bool
	trustFailures  string
}

func parseGlobalOptions(args []string) (globalOptions, []string, error) {
	var options globalOptions
	var flags, operands []string
	var terminated, versionRequested bool
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			terminated = true
			operands = append(operands, args...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			operands = append(operands, arg)
			continue
		}
		name, value, inline := strings.Cut(strings.TrimPrefix(arg, "-"), "=")
		if strings.HasPrefix(name, "-") {
			name = name[1:]
			if len(name) == 1 && shortOptions[name[0]] != "" {
				name = shortOptions[name[0]]
			}
		} else if !knownOption(name) {
			// A short option taking a value consumes the rest of the cluster.
			cluster := arg[1:]
			for len(cluster) > 0 {
				name = shortOptions[cluster[0]]
				if name == "" {
					return options, nil, fmt.Errorf("invalid option: -%c", cluster[0])
				}
				cluster = cluster[1:]
				if takesValue(name) {
					value, inline = strings.TrimPrefix(cluster, "="), cluster != ""
					break
				}
				if cluster == "" {
					break
				}
				flags = append(flags, "--"+name)
			}
		}
		if name == "cl" {
			name = "changelist"
		}
		if takesValue(name) && !inline {
			if len(args) == 0 {
				return options, nil, fmt.Errorf("--%s requires a value", name)
			}
			value, args = args[0], args[1:]
		}
		switch name {
		case "config-dir":
			options.configDir = value
		case "config-option":
			options.configOptions = append(options.configOptions, value)
		case "username":
			options.username = value
		case "password":
			options.password = value
		case "non-interactive":
			options.nonInteractive = true
		case "no-auth-cache":
			options.noAuthCache = true
		case "trust-server-cert-failures":
			options.trustFailures = value
		case "message":
			options.messageSet = true
			flags = append(flags, "--message="+value)
		case "help":
			operands = append([]string{"help"}, operands...)
		case "version":
			versionRequested = true
		default:
			flag := "--" + name
			if takesValue(name) || inline {
				flag += "=" + value
			}
			flags = append(flags, flag)
		}
	}
	if len(operands) == 0 {
		if versionRequested {
			options.quiet = slices.Contains(flags, "--quiet")
			return options, []string{"version"}, nil
		}
		return options, flags, nil
	}
	command := canonicalCommand(operands[0])
	if versionRequested && command != "help" {
		return options, nil, &optionError{command, "version"}
	}
	if allowed, ok := acceptedOptions[command]; ok {
		for _, flag := range flags {
			name, _, _ := strings.Cut(flag[2:], "=")
			if knownOption(name) && !containsOption(allowed, name) {
				return options, nil, &optionError{command, name}
			}
		}
	}
	depthSet := false
	for i, f := range flags {
		switch f {
		case "--recursive":
			flags[i] = "--depth=infinity"
		case "--non-recursive":
			depth := "files"
			switch command {
			case "status":
				depth = "immediates"
			case "add", "commit", "revert":
				depth = "empty"
			}
			flags[i] = "--depth=" + depth
		}
		if strings.HasPrefix(flags[i], "--depth=") {
			if depthSet {
				return options, nil, svn.NewError(svn.ErrCLArgParsingError, "Multiple depth options not allowed")
			}
			depthSet = true
		}
	}
	if command != "log" && command != "mergeinfo" && command != "status" && command != "proplist" && slices.Contains(flags, "--quiet") {
		options.quiet = true
		flags = slices.DeleteFunc(flags, func(f string) bool { return f == "--quiet" })
	}
	if len(flags) > 0 || terminated {
		flags = append(flags, "--")
	}
	return options, append(append([]string{operands[0]}, flags...), operands[1:]...), nil
}

func makeCallbacks(options globalOptions, stdin io.Reader, stdout, stderr io.Writer) (*ra.Callbacks, error) {
	configuration, err := config.Load(options.configDir)
	if err != nil {
		return nil, err
	}
	for _, override := range options.configOptions {
		if err := configuration.ApplyOverride(override); err != nil {
			return nil, err
		}
	}
	baton := auth.Baton{StorePasswords: !options.noAuthCache, StorePlaintext: auth.PlaintextAsk}
	if options.username != "" || options.password != "" {
		baton.Providers = append(baton.Providers, staticProvider{username: options.username, password: options.password})
	}
	if !options.noAuthCache {
		configDir := options.configDir
		if configDir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			configDir = filepath.Join(home, ".subversion")
		}
		baton.Providers = append(baton.Providers, auth.NewDiskProvider(filepath.Join(configDir, "auth")))
	}
	if !options.nonInteractive {
		baton.Prompt.Simple = simplePrompt(stdin, stderr)
		baton.Prompt.Username = usernamePrompt(stdin, stderr)
	}
	if options.trustFailures != "" {
		acceptedFailures, err := parseTrustFailures(options.trustFailures)
		if err != nil {
			return nil, err
		}
		baton.Prompt.SSLServerTrust = func(_ context.Context, _ string, failures uint32, _ string, _ bool) (*auth.Credentials, error) {
			if failures&^acceptedFailures != 0 {
				return nil, fmt.Errorf("%w: server certificate has unaccepted failures", svn.ErrAuthnCredsUnavailable)
			}
			return &auth.Credentials{Failures: failures, MaySave: !options.noAuthCache}, nil
		}
	}
	return &ra.Callbacks{Auth: baton, Config: configuration}, nil
}

type staticProvider struct {
	username string
	password string
}

func (provider staticProvider) Get(_ context.Context, kind auth.Kind, realm, preferredUsername string) (*auth.Credentials, error) {
	username := provider.username
	if username == "" {
		username = preferredUsername
	}
	switch kind {
	case auth.Simple:
		return &auth.Credentials{Kind: kind, Realm: realm, Username: username, Password: provider.password}, nil
	case auth.Username:
		return &auth.Credentials{Kind: kind, Realm: realm, Username: username}, nil
	default:
		return nil, fmt.Errorf("%w: %s", svn.ErrAuthnCredsUnavailable, kind)
	}
}

func (staticProvider) Save(context.Context, *auth.Credentials) error {
	return fmt.Errorf("%w: static credentials cannot be saved", svn.ErrAuthnCredsNotSaved)
}

func parseTrustFailures(value string) (uint32, error) {
	known := map[string]uint32{
		"not-yet-valid": sslNotYetValid,
		"expired":       sslExpired,
		"cn-mismatch":   sslCNMismatch,
		"unknown-ca":    sslUnknownCA,
		"other":         sslOther,
	}
	var failures uint32
	for _, name := range strings.Split(value, ",") {
		name = strings.TrimSpace(name)
		failure, ok := known[name]
		if !ok {
			return 0, fmt.Errorf("invalid certificate failure %q", name)
		}
		failures |= failure
	}
	return failures, nil
}

func simplePrompt(stdin io.Reader, stderr io.Writer) func(context.Context, string, string, bool) (*auth.Credentials, error) {
	return func(ctx context.Context, realm, username string, maySave bool) (*auth.Credentials, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if username == "" {
			value, err := readPromptLine(stdin, stderr, "Username: ")
			if err != nil {
				return nil, err
			}
			username = value
		}
		fmt.Fprintf(stderr, "Authentication realm: %s\nPassword for '%s': ", realm, username)
		password, err := readPassword(stdin)
		fmt.Fprintln(stderr)
		if err != nil {
			return nil, err
		}
		return &auth.Credentials{Username: username, Password: password, MaySave: maySave}, nil
	}
}

func usernamePrompt(stdin io.Reader, stderr io.Writer) func(context.Context, string, string, bool) (*auth.Credentials, error) {
	return func(ctx context.Context, _ string, username string, maySave bool) (*auth.Credentials, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if username == "" {
			value, err := readPromptLine(stdin, stderr, "Username: ")
			if err != nil {
				return nil, err
			}
			username = value
		}
		return &auth.Credentials{Username: username, MaySave: maySave}, nil
	}
}

func readPromptLine(input io.Reader, output io.Writer, prompt string) (string, error) {
	fmt.Fprint(output, prompt)
	line, err := bufio.NewReader(input).ReadString('\n')
	return strings.TrimSpace(line), err
}

func readPassword(input io.Reader) (string, error) {
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		value, err := term.ReadPassword(int(file.Fd()))
		return string(value), err
	}
	line, err := bufio.NewReader(input).ReadString('\n')
	return strings.TrimRight(line, "\r\n"), err
}
