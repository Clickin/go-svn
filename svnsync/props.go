package svnsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	svnprops "github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/svn"
)

const (
	encodingUTF8      = "UTF-8"
	encodingUTF8Short = "UTF8"
	encodingISO8859_1 = "ISO-8859-1"
	encodingISO8859_3 = "ISO-8859-3"
	iso8859HighStart  = 0xA0
	iso8859HighCount  = 256 - iso8859HighStart
)

var (
	errInvalidUTF8PropValue = errors.New("invalid UTF-8 property value")

	// ISO-8859-3 codepoints for bytes 0xA0..0xFF; utf8.RuneError marks undefined bytes.
	//nolint:gochecknoglobals // immutable character decoding table
	iso8859_3Table = [iso8859HighCount]rune{
		'\u00a0', 'Ħ', '˘', '£', '¤', utf8.RuneError, 'Ĥ', '§', '¨', 'İ', 'Ş', 'Ğ', 'Ĵ', '\u00ad', utf8.RuneError, 'Ż',
		'°', 'ħ', '²', '³', '´', 'µ', 'ĥ', '·', '¸', 'ı', 'ş', 'ğ', 'ĵ', '½', utf8.RuneError, 'ż',
		'À', 'Á', 'Â', utf8.RuneError, 'Ä', 'Ċ', 'Ĉ', 'Ç', 'È', 'É', 'Ê', 'Ë', 'Ì', 'Í', 'Î', 'Ï',
		utf8.RuneError, 'Ñ', 'Ò', 'Ó', 'Ô', 'Ġ', 'Ö', '×', 'Ĝ', 'Ù', 'Ú', 'Û', 'Ü', 'Ŭ', 'Ŝ', 'ß',
		'à', 'á', 'â', utf8.RuneError, 'ä', 'ċ', 'ĉ', 'ç', 'è', 'é', 'ê', 'ë', 'ì', 'í', 'î', 'ï',
		utf8.RuneError, 'ñ', 'ò', 'ó', 'ô', 'ġ', 'ö', '÷', 'ĝ', 'ù', 'ú', 'û', 'ü', 'ŭ', 'ŝ', '˙',
	}
)

// sync.c (1.15.0): normalize_string. Only svn:* properties are text.
func (o *operation) normalize(v []byte, count *int) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	switch strings.ToUpper(o.SourcePropEncoding) {
	case "", encodingUTF8, encodingUTF8Short:
		if !utf8.Valid(v) {
			return nil, errInvalidUTF8PropValue
		}
	case encodingISO8859_1, encodingISO8859_3:
		latin3 := strings.HasSuffix(o.SourcePropEncoding, "3")
		out := make([]byte, 0, len(v))
		for _, b := range v {
			r := rune(b)
			if latin3 && b >= iso8859HighStart {
				r = iso8859_3Table[b-iso8859HighStart]
				if r == utf8.RuneError {
					return nil, fmt.Errorf("undefined ISO-8859-3 byte %#x", b)
				}
			}
			out = utf8.AppendRune(out, r)
		}
		v = out
	default:
		return nil, fmt.Errorf("unsupported source property encoding %q", o.SourcePropEncoding)
	}
	if bytes.IndexByte(v, '\r') >= 0 {
		if count != nil {
			*count++
		}
		v = normalizeLineEndings(v)
	}
	return v, nil
}

func normalizeLineEndings(v []byte) []byte {
	out := make([]byte, 0, len(v))
	for i := 0; i < len(v); i++ {
		if v[i] == '\r' {
			out = append(out, '\n')
			if i+1 < len(v) && v[i+1] == '\n' {
				i++
			}
			continue
		}
		out = append(out, v[i])
	}
	return out
}

// trimR0Range removes or adjusts a leading revision 0 range from a mergeinfo
// rangelist, reporting whether the rangelist was modified.
func trimR0Range(r string) (string, bool) {
	switch r {
	case "0", "0*", "0-0", "0-0*":
		return "", true
	case "0-1":
		return "1", true
	}
	for _, drop := range [...]string{"0-0*,", "0-0,", "0*,", "0,"} {
		if rest, ok := strings.CutPrefix(r, drop); ok {
			return rest, true
		}
	}
	if rest, ok := strings.CutPrefix(r, "0-1*"); ok {
		return "1*" + rest, true
	}
	if rest, ok := strings.CutPrefix(r, "0-1,"); ok {
		return "1," + rest, true
	}
	if rest, ok := strings.CutPrefix(r, "0-"); ok {
		return "1-" + rest, true
	}
	return r, false
}

// sync.c: remove_r0_mergeinfo. Preserve the spelling of all other ranges and
// return v untouched when no r0 range is present.
func removeR0(v []byte) ([]byte, error) {
	hasR0 := false
	for line := range strings.SplitSeq(string(v), "\n") {
		if line == "" {
			continue
		}
		i := strings.LastIndexByte(line, ':')
		if i < 0 {
			return nil, svn.NewError(svn.ErrMergeinfoParseError, "Missing colon in svn:mergeinfo property")
		}
		if _, changed := trimR0Range(line[i+1:]); changed {
			hasR0 = true
		}
	}
	if !hasR0 {
		return v, nil
	}
	var lines []string
	for line := range strings.SplitSeq(string(v), "\n") {
		if line == "" {
			continue
		}
		i := strings.LastIndexByte(line, ':')
		r, _ := trimR0Range(line[i+1:])
		if r != "" {
			lines = append(lines, line[:i+1]+r)
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// svnsync.c: filter_props and the complementary commit/post-commit filters.
func filter(props svn.Props, custom, commit bool) svn.Props {
	out := make(svn.Props, len(props))
	for k, v := range props {
		atCommit := k == svnprops.Log || custom && k != svnprops.Author && k != svnprops.Date && !strings.HasPrefix(k, prefix)
		if atCommit == commit {
			out[k] = v
		}
	}
	return out
}

// sync.c: svnsync_normalize_revprops. A present zero-length value isn't a deletion.
func (o *operation) normalizeRevProps(p svn.Props) error {
	for k, v := range p {
		if v == nil {
			v = []byte{}
		}
		if svn.IsSVNProp(k) {
			var err error
			v, err = o.normalize(v, &o.normalizedRev)
			if err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		p[k] = v
	}
	return nil
}

// svnsync.c: write_revprops, remove_props_not_in_source. A nil source means
// initialize: don't remove pre-existing properties on the destination.
func (o *operation) writeProps(ctx context.Context, r svn.Revnum, write, source svn.Props, skip bool) error {
	if err := o.normalizeRevProps(write); err != nil {
		return err
	}
	var existing svn.Props
	if source != nil {
		var err error
		existing, err = o.Destination.RevProps(ctx, r)
		if err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(write)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.HasPrefix(k, prefix) {
			continue
		}
		v := write[k]
		if old, ok := existing[k]; skip && ok && bytes.Equal(old, v) {
			continue
		}
		if err := o.Destination.ChangeRevProp(ctx, r, k, v, nil, true); err != nil {
			return err
		}
	}
	return o.deleteExtraProps(ctx, r, existing, source)
}

func (o *operation) deleteExtraProps(ctx context.Context, r svn.Revnum, existing, source svn.Props) error {
	for _, k := range slices.Sorted(maps.Keys(existing)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := source[k]; ok || r == 0 && strings.HasPrefix(k, prefix) {
			continue
		}
		if err := o.Destination.ChangeRevProp(ctx, r, k, nil, nil, true); err != nil {
			return err
		}
	}
	return nil
}

func (o *operation) copyProps(ctx context.Context, r svn.Revnum, sync bool) error {
	props, err := o.Source.RevProps(ctx, r)
	if err != nil {
		return err
	}
	var source svn.Props
	if sync {
		source = props
		if source == nil {
			source = svn.Props{}
		}
	}
	if err = o.writeProps(ctx, r, props.Clone(), source, o.SkipUnchanged); err != nil {
		return err
	}
	o.copied(r, props)
	return nil
}

func (o *operation) copied(r svn.Revnum, props svn.Props) {
	suffix := ""
	for k := range props {
		if strings.HasPrefix(k, prefix) {
			suffix = " (svn:sync-* properties skipped)"
			break
		}
	}
	o.notify("Copied properties for revision %d%s.\n", r, suffix)
}
