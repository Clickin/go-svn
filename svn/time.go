package svn

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const (
	dateLayout            = "2006-01-02T15:04:05.000000Z"
	minCanonicalDateBytes = 22 // "YYYY-MM-DDTHH:MM:SS.fZ"
	maxCanonicalDateBytes = 27 // "YYYY-MM-DDTHH:MM:SS.ffffffZ"
	microsecondDigits     = 6
	nsPerMicrosecond      = 1000
	decimalBase           = 10
	maxMonth              = 12
	maxDay                = 31
	maxHour               = 23
	maxMinuteOrSecond     = 59
)

var legacyDatePattern = regexp.MustCompile(`^(Sun|Mon|Tue|Wed|Thu|Fri|Sat) (\d{1,2}) (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) (\d{4}) (\d{2}):(\d{2}):(\d{2})\.(\d{1,6}) \(day (\d{3}), dst ([01]), gmt_off ([+-]?\d{1,6})\)$`)

// FormatDate formats value as a canonical Subversion UTC microsecond timestamp.
func FormatDate(value time.Time) string {
	return value.UTC().Truncate(time.Microsecond).Format(dateLayout)
}

// ParseDate parses a canonical ISO-8601 UTC timestamp or legacy Subversion date.
func ParseDate(value string) (time.Time, error) {
	if parsed, ok := parseCanonicalDate(value); ok {
		return parsed, nil
	}
	if match := legacyDatePattern.FindStringSubmatch(value); match != nil {
		return parseLegacyDate(match)
	}
	return time.Time{}, NewError(ErrBadDate, fmt.Sprintf("%q", value))
}

func parseFixedDigits(s string) (int, bool) {
	n := 0
	for i := range len(s) {
		b := s[i]
		if b < '0' || b > '9' {
			return 0, false
		}
		n = n*10 + int(b-'0')
	}
	return n, true
}

func parseMicroseconds(frac string) (int, bool) {
	usec := 0
	for i := range microsecondDigits {
		usec *= 10
		if i < len(frac) {
			b := frac[i]
			if b < '0' || b > '9' {
				return 0, false
			}
			usec += int(b - '0')
		}
	}
	return usec, true
}

// parseCanonicalDate parses "YYYY-MM-DDTHH:MM:SS.f..fZ" (1..6 fractional digits)
// with zero heap allocations.
func parseCanonicalDate(value string) (time.Time, bool) {
	if len(value) < minCanonicalDateBytes || len(value) > maxCanonicalDateBytes {
		return time.Time{}, false
	}
	if value[4] != '-' || value[7] != '-' || value[10] != 'T' || value[13] != ':' || value[16] != ':' || value[19] != '.' || value[len(value)-1] != 'Z' {
		return time.Time{}, false
	}
	year, okYear := parseFixedDigits(value[0:4])
	month, okMonth := parseFixedDigits(value[5:7])
	day, okDay := parseFixedDigits(value[8:10])
	hour, okHour := parseFixedDigits(value[11:13])
	minute, okMin := parseFixedDigits(value[14:16])
	sec, okSec := parseFixedDigits(value[17:19])
	usec, okUsec := parseMicroseconds(value[20 : len(value)-1])
	if !okYear || !okMonth || !okDay || !okHour || !okMin || !okSec || !okUsec {
		return time.Time{}, false
	}
	if month < 1 || month > maxMonth || day < 1 || day > maxDay || hour > maxHour || minute > maxMinuteOrSecond || sec > maxMinuteOrSecond {
		return time.Time{}, false
	}
	parsed := time.Date(year, time.Month(month), day, hour, minute, sec, usec*nsPerMicrosecond, time.UTC)
	if parsed.Year() != year || int(parsed.Month()) != month || parsed.Day() != day {
		return time.Time{}, false
	}
	return parsed, true
}

func parseLegacyDate(match []string) (time.Time, error) {
	month, err := time.Parse("Jan", match[3])
	if err != nil {
		return time.Time{}, Wrap(ErrBadDate, "", err)
	}
	fields := [6]string{match[2], match[4], match[5], match[6], match[7], match[11]}
	var values [6]int
	for i, field := range fields {
		value, parseErr := strconv.Atoi(field)
		if parseErr != nil {
			return time.Time{}, Wrap(ErrBadDate, "", parseErr)
		}
		values[i] = value
	}
	day, year, hour, minute, sec, offsetSeconds := values[0], values[1], values[2], values[3], values[4], values[5]
	if day < 1 || day > maxDay || hour < 0 || hour > maxHour || minute < 0 || minute > maxMinuteOrSecond || sec < 0 || sec > maxMinuteOrSecond {
		return time.Time{}, NewError(ErrBadDate, "invalid calendar time")
	}
	microsecond, ok := parseMicroseconds(match[8])
	if !ok {
		return time.Time{}, NewError(ErrBadDate, "invalid fractional seconds")
	}
	location := time.FixedZone("legacy-svn", offsetSeconds)
	parsed := time.Date(year, month.Month(), day, hour, minute, sec, microsecond*nsPerMicrosecond, location)
	if parsed.Year() != year || int(parsed.Month()) != int(month.Month()) || parsed.Day() != day {
		return time.Time{}, NewError(ErrBadDate, "invalid calendar date")
	}
	return parsed.UTC(), nil
}
