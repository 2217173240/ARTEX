package db

import "github.com/Autumn-27/artex/notify"

// Severity is a typed vulnerability severity level (critical|high|medium|low).
type Severity string

// SeverityRank returns the canonical ordinal rank for a vulnerability severity:
// critical=4, high=3, medium=2, low=1, and 0 for empty/unrecognized values.
// Delegates to the single ranking table in notify so severity ordering never
// drifts across db, notify, report, or server.
func SeverityRank(severity string) int {
	return notify.SeverityRank(severity)
}

// Rank returns the ordinal rank of s (0 if unknown).
func (s Severity) Rank() int { return SeverityRank(string(s)) }

// Valid reports whether s is a known finding severity level.
func (s Severity) Valid() bool { return ValidSeverity(string(s)) }

// String returns the string form of s.
func (s Severity) String() string { return string(s) }
