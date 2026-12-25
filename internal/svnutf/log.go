package svnutf

import (
	"slices"

	"github.com/otuschhoff/go-svn/internal/apr"
	"github.com/otuschhoff/go-svn/svn"
)

const (
	logSearchNoAuthor   = "(no author)"
	logSearchNoDate     = "(no date)"
	logSearchDateLayout = "2006-01-02 15:04:05 -0700 (Mon, 02 Jan 2006)"
	logSearchBaseFields = 3 // author, date, message
)

// LogSearch is an OR of --search groups, each containing ANDed globs.
// svn/svn.c:2051-2087,2713-2725; svn/log-cmd.c:135-225.
type LogSearch [][]string

// Add starts a new group with pattern, or extends the last group when and is set.
func (s *LogSearch) Add(pattern string, and bool) error {
	if s == nil {
		return svn.ErrIncorrectParams
	}
	key, ok := SearchKey(pattern)
	if !ok {
		return svn.ErrUtf8procError
	}
	if !and || len(*s) == 0 {
		*s = append(*s, nil)
	}
	i := len(*s) - 1
	(*s)[i] = append((*s)[i], "*"+key+"*")
	return nil
}

// Match reports whether any group matches entry.
// Match fields separately, before XML escaping (svn/log-cmd.c:325-354,540-558).
func (s LogSearch) Match(entry *svn.LogEntry, human, quiet bool) bool {
	if len(s) == 0 {
		return true
	}
	if entry == nil {
		return false
	}
	fields := searchFields(entry, human, quiet)
	for _, group := range s {
		if matchesAll(group, fields) {
			return true
		}
	}
	return false
}

func matchesAll(group, fields []string) bool {
	for _, pattern := range group {
		if !slices.ContainsFunc(fields, func(field string) bool { return apr.Match(pattern, field) }) {
			return false
		}
	}
	return true
}

func searchFields(entry *svn.LogEntry, human, quiet bool) []string {
	fields := make([]string, 0, logSearchBaseFields+len(entry.ChangedPaths))
	add := func(value string) {
		if key, ok := SearchKey(value); ok {
			fields = append(fields, key)
		}
	}
	if human && entry.Author == "" {
		add(logSearchNoAuthor)
	} else if entry.Author != "" {
		add(entry.Author)
	}
	if !entry.Date.IsZero() {
		if human {
			add(entry.Date.Local().Format(logSearchDateLayout))
		} else {
			add(svn.FormatDate(entry.Date))
		}
	} else if human {
		add(logSearchNoDate)
	}
	if !quiet {
		add(entry.Message)
	}
	for _, change := range entry.ChangedPaths {
		add(change.Path)
		if change.CopyfromPath != "" && change.CopyfromRev.IsValid() {
			add(change.CopyfromPath)
		}
	}
	return fields
}
