package snowflake

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func releaseFixture() DBTRelease {
	return DBTRelease{
		Connection: "ORG-TEST", Account: "XY12345", Region: "AWS_EU_CENTRAL_1", User: "CI", Role: "ORDERS_DEPLOY", Warehouse: "BUILD",
		Database: "DB", Schema: "S", Project: "P", Repository: "REPO", Origin: "https://example.org/orders.git",
		Commit: strings.Repeat("a", 40), ProjectDirectory: "orders", Runtime: "1.12.3", Target: "test",
	}
}

func TestDBTReleaseStatements(t *testing.T) {
	r := releaseFixture()
	db, m, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	c := NewDBTReleaseClient(&Client{db: db}, r)
	source := "'@DB.S.REPO/commits/" + r.Commit + "/orders'"
	// A project containing packages.yml must never implicitly run dbt deps.
	m.ExpectExec(`CREATE DBT PROJECT "DB"."S"."P" FROM ` + source + ` DBT_VERSION = '1.12.3' DEFAULT_TARGET = 'test' AUTO_COMPILE = FALSE DEFAULT_WRITEBACK = FALSE`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, c.Submit(t.Context(), true))
	m.ExpectExec(`ALTER DBT PROJECT "DB"."S"."P" DEPLOY FROM ` + source).WillReturnError(errors.New("private-canary"))
	err = c.Submit(t.Context(), false)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-canary")
	require.NoError(t, m.ExpectationsWereMet())
	r.ProjectDirectory = "."
	require.Equal(t, "@DB.S.REPO/commits/"+r.Commit, r.source(r.Commit))
}

func TestDBTReleasePreflight(t *testing.T) {
	for _, tc := range []string{"ok", "stage", "wrongStage", "account", "region", "role", "user", "warehouse", "origin", "owner", "compile", "writeback", "environment", "missingEnvironment", "integrations", "revision", "legacy", "runtime", "target"} {
		t.Run(tc, func(t *testing.T) {
			r := releaseFixture()
			db, m, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()
			c := NewDBTReleaseClient(&Client{db: db}, r)
			change := func(field, value string) string {
				if tc == field {
					return "DRIFT"
				}
				return value
			}
			m.ExpectQuery("SELECT CURRENT_ACCOUNT(), CURRENT_REGION(), CURRENT_ROLE(), CURRENT_USER(), CURRENT_WAREHOUSE()").WillReturnRows(sqlmock.NewRows([]string{"account", "region", "role", "user", "warehouse"}).AddRow(change("account", r.Account), change("region", r.Region), change("role", r.Role), change("user", r.User), change("warehouse", r.Warehouse)))
			switch tc {
			case "account", "region", "role", "user", "warehouse":
			default:
				m.ExpectQuery(`SHOW GIT REPOSITORIES LIKE 'REPO' IN SCHEMA "DB"."S"`).WillReturnRows(sqlmock.NewRows([]string{"name", "database_name", "schema_name", "origin"}).AddRow("REPO", "DB", "S", change("origin", r.Origin)))
				if tc != "origin" {
					from := `{"git_url":"` + r.Origin + `","git_commit":"` + change("revision", r.Commit) + `"}`
					if tc == "stage" || tc == "wrongStage" {
						from = `{"stage_url":"` + change("wrongStage", r.source(r.Commit)) + `","git_commit":"` + r.Commit + `"}`
					}
					var env any
					if tc == "environment" {
						env = "private-canary"
					}
					m.ExpectQuery(`DESCRIBE DBT PROJECT "DB"."S"."P"`).WillReturnRows(sqlmock.NewRows([]string{"name", "owner", "default_version", "last_deployed_from", "dbt_version", "default_target", "auto_compile", "default_writeback", "external_access_integrations", change("missingEnvironment", "default_environment")}).AddRow("P", change("owner", r.Role), change("legacy", "LIVE"), from, change("runtime", r.Runtime), change("target", r.Target), change("compile", "false"), change("writeback", "false"), change("integrations", "[]"), env))
				}
			}
			err = c.Preflight(t.Context(), r.Commit)
			if tc == "ok" || tc == "stage" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "private-canary")
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}

func TestDBTReleaseInputs(t *testing.T) {
	for _, edit := range []func(*DBTRelease){
		func(r *DBTRelease) { r.Commit = "branches/main" },
		func(r *DBTRelease) { r.ProjectDirectory = "../orders" },
		func(r *DBTRelease) { r.ProjectDirectory = "a/./b" },
		func(r *DBTRelease) { r.ProjectDirectory = "orders'" },
		func(r *DBTRelease) { r.Origin = "https://user:pass@example.org/orders" },
		func(r *DBTRelease) { r.Origin = "https://example.org/orders?token=value" },
		func(r *DBTRelease) { r.Connection = "org-host.invalid" },
		func(r *DBTRelease) { r.Project = `foo"` },
		func(r *DBTRelease) { r.Runtime = "latest" },
		func(r *DBTRelease) { r.Target = "test'" },
		func(r *DBTRelease) { r.Role = "ACCOUNTADMIN" },
	} {
		r := releaseFixture()
		edit(&r)
		require.False(t, r.Valid())
		require.Error(t, NewDBTReleaseClient(nil, r).Submit(t.Context(), true))
	}
}
