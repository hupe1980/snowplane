package v1alpha1

import (
	"maps"
	"strings"
)

const allPrivileges = "ALL PRIVILEGES"

// A privilege accepted by any validation rule must not trigger an unknown
// privilege warning. Build the lookup once and retain additional known names
// for targets that do not yet have compatibility rules.
var knownPrivileges = func() map[string]struct{} {
	known := map[string]struct{}{
		"APPLY BUDGET":                 {},
		"APPLYBUDGET":                  {},
		"CREATE ALERT":                 {},
		"CREATE APPLICATION":           {},
		"CREATE APPLICATION PACKAGE":   {},
		"CREATE AUTHENTICATION POLICY": {},
		"CREATE COMPUTE POOL":          {},
		"CREATE DYNAMIC TABLE":         {},
		"CREATE EXTERNAL VOLUME":       {},
		"CREATE NETWORK RULE":          {},
		"CREATE PASSWORD POLICY":       {},
		"CREATE SESSION POLICY":        {},
		"CREATE STREAMLIT":             {},
		"MONITOR EXECUTION":            {},
		"REBUILD":                      {},
		"REFERENCE_USAGE":              {},
	}
	maps.Copy(known, validAccountPrivileges)
	for _, privileges := range validObjectPrivileges {
		maps.Copy(known, privileges)
	}
	return known
}()

// IsKnownPrivilege reports whether the given privilege name is in the set of
// known Snowflake privileges. Comparison is case-insensitive. Unknown
// privileges are not necessarily invalid — Snowflake may have added new
// privilege names that Snowplane has not yet catalogued.
func IsKnownPrivilege(privilege string) bool {
	_, known := knownPrivileges[strings.ToUpper(strings.TrimSpace(privilege))]
	return known
}
