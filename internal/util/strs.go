package util

import "strings"

// Truncate returns s if it is shorter than n bytes, otherwise the first n bytes
// followed by "...". Used to bound log/error fields.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// LastLine returns the last non-empty line of s with surrounding whitespace
// trimmed, or "" if all lines are empty.
func LastLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}
