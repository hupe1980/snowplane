package preflight

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func validSettings(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"SNOWPLANE_E2E_OPT_IN":  "isolated-sandbox",
		"SNOWPLANE_E2E_ACCOUNT": "org-sandbox",
		"SNOWPLANE_E2E_OWNER":   "sandbox-team",
		"SNOWPLANE_E2E_LEDGER":  filepath.Join(t.TempDir(), "effects.jsonl"),
		"SNOWFLAKE_ACCOUNT":     "org-sandbox",
		"SNOWFLAKE_ROLE":        "SNOWPLANE_E2E_WH",
		"SNOWFLAKE_USER":        "SNOWPLANE_E2E_USER",
	}
}

func TestPreflightRefusesUnscopedOrAdministrativeIdentity(t *testing.T) {
	for key, value := range map[string]string{
		"SNOWPLANE_E2E_OPT_IN":  "",
		"SNOWPLANE_E2E_OWNER":   "",
		"SNOWPLANE_E2E_ACCOUNT": "",
		"SNOWFLAKE_ACCOUNT":     "production-canary",
		"SNOWFLAKE_USER":        "other",
		"SNOWPLANE_E2E_LEDGER":  "relative.jsonl",
		"GITHUB_EVENT_NAME":     "pull_request",
	} {
		t.Run(key, func(t *testing.T) {
			settings := validSettings(t)
			path := settings["SNOWPLANE_E2E_LEDGER"]
			settings[key] = value
			_, err := Open(func(name string) string {
				require.NotContains(t, name, "PASSWORD")
				require.NotContains(t, name, "PRIVATE_KEY")
				return settings[name]
			})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "canary")
			require.NoFileExists(t, path)
		})
	}
	for _, role := range []string{"", "SYSADMIN", "ACCOUNTADMIN", "SECURITYADMIN", "SNOWPLANE_E2E_ADMIN", "PUBLIC", "unscoped"} {
		s := validSettings(t)
		s["SNOWFLAKE_ROLE"] = role
		_, err := Open(func(k string) string { return s[k] })
		require.Error(t, err, role)
		require.NoFileExists(t, s["SNOWPLANE_E2E_LEDGER"])
	}
}

func TestLedgerRecordsIntentBeforeMutationAndRejectsReuse(t *testing.T) {
	s := validSettings(t)
	get := func(k string) string { return s[k] }
	run, err := Open(get)
	require.NoError(t, err)
	defer run.Close()
	require.Error(t, run.CheckSession("other", s["SNOWFLAKE_USER"], s["SNOWFLAKE_ROLE"]))
	require.Error(t, run.CheckSession(s["SNOWFLAKE_ACCOUNT"], s["SNOWFLAKE_USER"], "ACCOUNTADMIN"))
	require.NoError(t, run.CheckSession(s["SNOWFLAKE_ACCOUNT"], s["SNOWFLAKE_USER"], s["SNOWFLAKE_ROLE"]))
	require.Error(t, run.Record("create", "warehouse", "FOREIGN_NAME"))
	require.Error(t, run.Record("create", "warehouse", "BAD\n"+run.Prefix))
	name := run.Prefix + "WH"
	require.NoError(t, run.Record("create", "warehouse", name))
	// Simulate an interrupt before a result. The durable entry still owns cleanup.
	data, err := os.ReadFile(s["SNOWPLANE_E2E_LEDGER"])
	require.NoError(t, err)
	require.Contains(t, string(data), name)
	require.Contains(t, string(data), "sandbox-team")
	require.NotContains(t, string(data), s["SNOWFLAKE_USER"])
	require.Equal(t, 1, strings.Count(string(data), name))
	_, err = Open(get)
	require.Error(t, err)
	require.NoError(t, run.Record("removed", "warehouse", name))
}
