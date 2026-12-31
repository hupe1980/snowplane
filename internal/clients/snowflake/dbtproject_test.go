package snowflake

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestDBTProjectObservation(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("a", 40)
	const origin = "https://example.org/private-canary"
	git := `{"git_commit":"` + commit + `","git_url":"` + origin + `","user":"private-canary"}`
	for _, tc := range []struct{ name, model, source, target, compile, want string }{
		{"matching", "LIVE", git, "test", "false", "DeploymentObserved"},
		{"numbered", "VERSION$1", git, "test", "false", "LegacyVersionModel"},
		{"noModel", "", git, "test", "false", "ProvenanceUnavailable"},
		{"unknown", "LIVE", "", "test", "false", "ProvenanceUnavailable"},
		{"partial", "LIVE", `{"git_commit":"abc123"}`, "test", "false", "ProvenanceUnavailable"},
		{"stage", "LIVE", `{"stage_url":"private-canary","git_commit":"` + commit + `"}`, "test", "false", "ProvenanceUnavailable"},
		{"ambiguous", "LIVE", strings.Replace(git, `"user"`, `"git_commit"`, 1), "test", "false", "ProvenanceUnavailable"},
		{"wrongRepo", "LIVE", strings.Replace(git, origin, "https://other.invalid", 1), "test", "false", "SourceMismatch"},
		{"wrongCommit", "LIVE", strings.Replace(git, commit, strings.Repeat("b", 40), 1), "test", "false", "RevisionMismatch"},
		{"wrongTarget", "LIVE", git, "private-canary", "false", "SettingsMismatch"},
		{"autoCompile", "LIVE", git, "test", "true", "SettingsMismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectQuery(`DESCRIBE DBT PROJECT "Db"."S"."P"`).
				WillReturnRows(sqlmock.NewRows([]string{"name", "default_version", "last_deployed_from", "dbt_version", "default_target", "auto_compile", "default_writeback", "external_access_integrations", "default_environment", "comment"}).
					AddRow("P", tc.model, tc.source, "1.12.3", tc.target, tc.compile, false, "[]", nil, "private-canary"))
			obs, err := NewDBTProjectClient(&Client{db: db}).Observe(t.Context(), NewSchemaObjectIdentifier("Db", "S", "P"), DBTProjectExpectation{Origin: origin, Runtime: "1.12.3", Target: "test", Commit: commit})
			require.NoError(t, err)
			require.Equal(t, tc.want, obs.State)
			if tc.want == "DeploymentObserved" {
				require.Equal(t, commit, obs.Commit)
			}
			public, err := json.Marshal(obs)
			require.NoError(t, err)
			require.NotContains(t, string(public), "private-canary")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDBTProjectReadFailures(t *testing.T) {
	for _, name := range []string{"driver", "wrongCase", "duplicate", "empty"} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()
			query := mock.ExpectQuery(`DESCRIBE DBT PROJECT "Db"."S"."P"`)
			rows := sqlmock.NewRows([]string{"name", "default_version"})
			switch name {
			case "driver":
				query.WillReturnError(errors.New("private-canary"))
			case "wrongCase":
				query.WillReturnRows(rows.AddRow("p", "LIVE"))
			case "duplicate":
				query.WillReturnRows(rows.AddRow("P", "LIVE").AddRow("P", "LIVE"))
			default:
				query.WillReturnRows(rows)
			}
			_, err = NewDBTProjectClient(&Client{db: db}).Observe(t.Context(), NewSchemaObjectIdentifier("Db", "S", "P"), DBTProjectExpectation{})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-canary")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDBTProjectSettings(t *testing.T) {
	expected := DBTProjectExpectation{Origin: "https://example.org/repo", Commit: strings.Repeat("a", 40), Runtime: "1.12.3", Target: "test"}
	for _, tc := range []struct{ key, value, want string }{
		{"default_environment", "private-canary", "SettingsMismatch"},
		{"auto_compile", "TRUE", "SettingsMismatch"},
		{"default_writeback", "TRUE", "SettingsMismatch"},
		{"external_access_integrations", "[private-canary]", "SettingsMismatch"},
		{"dbt_version", "1.11.11", "SettingsMismatch"},
		{"dbt_version", "", "ProvenanceUnavailable"},
		{"auto_compile", "", "ProvenanceUnavailable"},
		{"default_writeback", "", "ProvenanceUnavailable"},
		{"external_access_integrations", "", "DeploymentObserved"},
	} {
		row := map[string]string{
			"default_version": "LIVE", "last_deployed_from": `{"git_url":"` + expected.Origin + `","git_commit":"` + expected.Commit + `"}`,
			"default_target": "test", "auto_compile": "FALSE", "default_writeback": "FALSE", "dbt_version": "1.12.3",
		}
		row[tc.key] = tc.value
		require.Equal(t, tc.want, projectEvidence(&dbtProjectRow{row, true}, expected, "").State)
		// A pending revision must not hide a setting that can compile or
		// fetch dependencies, or an incomplete deployment record.
		next := expected
		next.Commit = strings.Repeat("b", 40)
		want := tc.want
		if want == "DeploymentObserved" {
			want = "RevisionMismatch"
		}
		require.Equal(t, want, projectEvidence(&dbtProjectRow{row, true}, next, "").State)
		require.Equal(t, "ProvenanceUnavailable", projectEvidence(&dbtProjectRow{row, false}, expected, "").State)
	}
}
