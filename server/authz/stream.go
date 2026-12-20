package authz

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/otuschhoff/go-svn/svn"
)

const space = " \t\v\f\r\n"

type location struct {
	file string
	line int
}

func (l location) wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: line %d: %w", l.file, l.line, err)
}

func invalid(format string, args ...any) error {
	return svn.NewError(svn.ErrAuthzInvalidConfig, fmt.Sprintf(format, args...))
}

func malformed(msg string) error { return svn.NewError(svn.ErrMalformedFile, msg) }

// Ported from subversion/libsvn_subr/config_file.c (1.15.0): svn_config__parse_stream,
// parse_section_name, parse_option, parse_value_continuation_lines.
// Unlike config.Document we need every occurrence, in order, with original case.
func (p *parser) parseFile(src io.Reader, global bool) error {
	file := "authz"
	if global {
		file = "global groups"
	}
	seen := map[string]bool{}
	var section, name string
	var start location
	var value strings.Builder
	flush := func() error {
		if start.line == 0 {
			return nil
		}
		err := p.add(section, name, value.String(), start, global)
		value.Reset()
		start.line = 0
		return err
	}
	r := bufio.NewReader(src)
	for n := 1; ; n++ {
		loc := location{file, n}
		line, err := r.ReadString('\n')
		if err != nil && err != io.EOF {
			return loc.wrap(err)
		}
		if len(line) == 0 {
			return flush()
		}
		line = strings.TrimLeft(line, "\r")
		if n == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		trimmed := strings.TrimLeft(line, space)
		indented := len(trimmed) != len(line)
		if start.line != 0 && indented && trimmed != "" {
			value.WriteByte(' ')
			value.WriteString(strings.TrimRight(trimmed, space))
			continue
		}
		if err := flush(); err != nil {
			return err
		}
		if trimmed == "" {
			continue
		}
		switch trimmed[0] {
		case '#':
			if indented {
				return loc.wrap(malformed("Comment must start in the first column"))
			}
		case '[':
			if indented {
				return loc.wrap(malformed("Section header must start in the first column"))
			}
			header, _, _ := strings.Cut(line[1:], "\x00")
			var ok bool
			section, _, ok = strings.Cut(header, "]")
			if !ok {
				return loc.wrap(malformed("Section header must end with ']'"))
			}
			if err := p.open(section, seen, global); err != nil {
				return loc.wrap(err)
			}
		default:
			if section == "" {
				return loc.wrap(malformed("Section header expected"))
			}
			if indented {
				return loc.wrap(malformed("Option expected"))
			}
			sep := strings.IndexAny(line, ":=\x00")
			if sep < 0 || line[sep] == 0 {
				return loc.wrap(malformed("Option must end with ':' or '='"))
			}
			name = strings.TrimRight(line[:sep], space)
			start = loc
			value.WriteString(strings.Trim(line[sep+1:], space))
		}
	}
}

// Ported from subversion/libsvn_repos/authz_parse.c (1.15.0): check_open_section, groups_open_section, rules_open_section
func (p *parser) open(section string, seen map[string]bool, global bool) error {
	if seen[section] {
		file := "authz"
		if global {
			file = "global groups"
		}
		return invalid("Section appears more than once in the %s file: [%s]", file, section)
	}
	seen[section] = true
	if section == "groups" {
		return nil
	}
	if global {
		return invalid("Section is not valid in the global group file: [%s]", section)
	}
	if section == "aliases" {
		return nil
	}
	return p.openRule(section)
}
