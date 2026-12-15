package search

import "strings"

// SQL returns the statement for one type without a scope condition, so a test can ask the planner about it.
func SQL(t Type) string { return strings.Replace(queries[t].sql, "%s", "", 1) }
