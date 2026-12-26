package core

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var validNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// ValidateProjectName checks that a project or server alias name is safe for use as
// a single path segment on POSIX and Windows filesystems.
func ValidateProjectName(s string) error {
	if s == "" {
		return errors.New("name must not be empty")
	}
	if strings.ContainsRune(s, 0) {
		return errors.New("name must not contain NUL bytes")
	}
	if strings.Contains(s, "..") {
		return fmt.Errorf("%q must not contain \"..\"", s)
	}
	if strings.HasSuffix(s, ".") {
		return fmt.Errorf("%q must not end with \".\"", s)
	}
	if !validNameRe.MatchString(s) {
		return fmt.Errorf("%q must match %s", s, validNameRe.String())
	}
	base := s
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		base = s[:dot]
	}
	if _, reserved := windowsReservedNames[strings.ToUpper(base)]; reserved {
		return fmt.Errorf("%q is a reserved device name", s)
	}
	return nil
}
