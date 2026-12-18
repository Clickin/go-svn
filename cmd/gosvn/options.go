package main

import (
	"fmt"
	"strings"
)

// svn/svn.c: supported options in help order, after alias expansion.
var acceptedOptions = map[string]string{
	"add":        "targets non-recursive depth quiet force no-ignore auto-props no-auto-props parents",
	"auth":       "",
	"blame":      "revision verbose use-merge-history incremental xml extensions force",
	"cat":        "revision ignore-keywords",
	"changelist": "quiet recursive depth remove targets changelist",
	"checkout":   "revision quiet non-recursive depth force ignore-externals compatible-version store-pristine",
	"cleanup":    "remove-unversioned remove-ignored vacuum-pristines include-externals quiet",
	"commit":     "quiet non-recursive depth targets no-unlock message file force-log editor-cmd with-revprop changelist keep-changelists include-externals",
	"copy":       "revision quiet ignore-externals parents message file with-revprop pin-externals",
	"delete":     "force quiet targets message with-revprop keep-local",
	"diff":       "revision change old new non-recursive depth diff-cmd internal-diff extensions no-diff-added no-diff-deleted ignore-properties properties-only show-copies-as-adds notice-ancestry summarize changelist force xml git patch-compatible",
	"export":     "revision quiet non-recursive depth force native-eol ignore-externals ignore-keywords",
	"help":       "verbose",
	"import":     "quiet non-recursive depth auto-props force no-auto-props message with-revprop no-ignore parents",
	"info":       "revision recursive human-readable depth targets incremental xml changelist include-externals show-item no-newline",
	"list":       "revision verbose recursive depth xml include-externals search",
	"lock":       "targets message force quiet",
	"log":        "revision change quiet verbose use-merge-history targets stop-on-copy incremental xml limit with-all-revprops with-no-revprops with-revprop depth diff diff-cmd internal-diff extensions search search-and",
	"merge":      "revision change non-recursive depth quiet force dry-run record-only extensions ignore-ancestry accept reintegrate allow-mixed-revisions",
	"mergeinfo":  "revision recursive quiet verbose depth show-revs log incremental",
	"mkdir":      "quiet parents message with-revprop",
	"move":       "quiet force parents message file with-revprop revision",
	"patch":      "quiet dry-run strip reverse-diff ignore-whitespace",
	"propdel":    "quiet recursive depth revision revprop changelist",
	"propedit":   "revision revprop message file editor-cmd with-revprop force",
	"propget":    "verbose recursive depth revision revprop strict no-newline xml changelist show-inherited-props",
	"proplist":   "verbose recursive depth revision quiet revprop xml changelist show-inherited-props",
	"propset":    "file quiet revision targets recursive depth revprop force changelist",
	"relocate":   "ignore-externals",
	"resolve":    "targets recursive depth quiet accept",
	"resolved":   "targets recursive depth quiet",
	"revert":     "targets recursive depth quiet changelist remove-added",
	"status":     "show-updates verbose non-recursive depth revision quiet no-ignore xml ignore-externals",
	"switch":     "revision non-recursive depth set-depth quiet diff3-cmd ignore-externals ignore-ancestry force accept relocate",
	"unlock":     "targets force quiet",
	"update":     "revision non-recursive depth set-depth quiet diff3-cmd force ignore-externals changelist accept parents adds-as-modification",
	"upgrade":    "quiet compatible-version",
	"version":    "quiet verbose",
}

var shortOptions = map[byte]string{
	'h': "help",
	'm': "message",
	'q': "quiet",
	'R': "recursive",
	'N': "non-recursive",
	'H': "human-readable",
	'c': "change",
	'r': "revision",
	'F': "file",
	'v': "verbose",
	'u': "show-updates",
	'x': "extensions",
	'l': "limit",
	'g': "use-merge-history",
}

func takesValue(name string) bool {
	switch name {
	case "message", "change", "revision", "file", "encoding", "username", "password",
		"extensions", "targets", "depth", "set-depth", "trust-server-cert-failures",
		"diff3-cmd", "editor-cmd", "old", "new", "config-dir", "config-option",
		"native-eol", "limit", "changelist", "with-revprop", "accept", "show-revs",
		"strip", "diff-cmd", "search", "search-and", "show-item", "x-viewspec",
		"compatible-version", "store-pristine":
		return true
	}
	return false
}

func containsOption(list, name string) bool {
	return strings.Contains(" "+list+" ", " "+name+" ")
}

func knownOption(name string) bool {
	if containsOption("encoding x-viewspec show-passwords drop summarise", name) {
		return true
	}
	for _, list := range acceptedOptions {
		if containsOption(list, name) {
			return true
		}
	}
	return false
}

type optionError struct{ command, name string }

func (e *optionError) Error() string {
	label := "--" + e.name
	for short, long := range shortOptions {
		if long == e.name {
			label = fmt.Sprintf("-%c [%s]", short, label)
		}
	}
	if takesValue(e.name) {
		label += " ARG"
	}
	return fmt.Sprintf("Subcommand '%s' doesn't accept option '%s'\nType '%s help %s' for usage.", e.command, label, programName(), e.command)
}
