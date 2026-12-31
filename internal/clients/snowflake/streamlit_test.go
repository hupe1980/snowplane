package snowflake

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

func TestBuildCreateStreamlitSQL(t *testing.T) {
	t.Parallel()

	t.Run("BasicCreate", func(t *testing.T) {
		t.Parallel()

		opts := CreateStreamlitOptions{
			Name: NewSchemaObjectIdentifier("DB", "SCH", "MY_APP"),
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `CREATE STREAMLIT "DB"."SCH"."MY_APP"`)
		assert.NotContains(t, sql, "FROM")
		assert.NotContains(t, sql, "MAIN_FILE")
		assert.NotContains(t, sql, "QUERY_WAREHOUSE")
	})

	t.Run("WithFrom", func(t *testing.T) {
		t.Parallel()

		from := "@my_stage/streamlit"
		opts := CreateStreamlitOptions{
			Name: NewSchemaObjectIdentifier("DB", "SCH", "APP"),
			From: &from,
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `FROM '@my_stage/streamlit'`)
	})

	t.Run("WithMainFile", func(t *testing.T) {
		t.Parallel()

		mainFile := "app.py"
		opts := CreateStreamlitOptions{
			Name:     NewSchemaObjectIdentifier("DB", "SCH", "APP"),
			MainFile: &mainFile,
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `MAIN_FILE = 'app.py'`)
	})

	t.Run("WithQueryWarehouse", func(t *testing.T) {
		t.Parallel()

		wh := "MY_WH"
		opts := CreateStreamlitOptions{
			Name:           NewSchemaObjectIdentifier("DB", "SCH", "APP"),
			QueryWarehouse: &wh,
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `QUERY_WAREHOUSE = "MY_WH"`)
	})

	t.Run("WithTitle", func(t *testing.T) {
		t.Parallel()

		title := "My Dashboard"
		opts := CreateStreamlitOptions{
			Name:  NewSchemaObjectIdentifier("DB", "SCH", "APP"),
			Title: &title,
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `TITLE = 'My Dashboard'`)
	})

	t.Run("WithExternalAccessIntegrations", func(t *testing.T) {
		t.Parallel()

		opts := CreateStreamlitOptions{
			Name:                       NewSchemaObjectIdentifier("DB", "SCH", "APP"),
			ExternalAccessIntegrations: []string{"INT_A", "INT_B"},
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `EXTERNAL_ACCESS_INTEGRATIONS = ("INT_A", "INT_B")`)
	})

	t.Run("FullOptions", func(t *testing.T) {
		t.Parallel()

		from := "@db.sch.stage/dir"
		mainFile := "streamlit_main.py"
		wh := "COMPUTE_WH"
		comment := "Production dashboard"
		title := "Revenue Dashboard"
		opts := CreateStreamlitOptions{
			Name:                       NewSchemaObjectIdentifier("PROD", "PUBLIC", "REVENUE_APP"),
			From:                       &from,
			MainFile:                   &mainFile,
			QueryWarehouse:             &wh,
			Comment:                    &comment,
			Title:                      &title,
			ExternalAccessIntegrations: []string{"PYPI_INT"},
		}

		sql, err := buildCreateStreamlitSQL(opts)
		require.NoError(t, err)
		assert.Contains(t, sql, `CREATE STREAMLIT "PROD"."PUBLIC"."REVENUE_APP"`)
		assert.Contains(t, sql, `FROM '@db.sch.stage/dir'`)
		assert.Contains(t, sql, `MAIN_FILE = 'streamlit_main.py'`)
		assert.Contains(t, sql, `QUERY_WAREHOUSE = "COMPUTE_WH"`)
		assert.Contains(t, sql, `COMMENT = 'Production dashboard'`)
		assert.Contains(t, sql, `TITLE = 'Revenue Dashboard'`)
		assert.Contains(t, sql, `EXTERNAL_ACCESS_INTEGRATIONS = ("PYPI_INT")`)
	})
}

func TestCreateStreamlitOptions_Validate(t *testing.T) {
	t.Parallel()

	t.Run("Valid", func(t *testing.T) {
		t.Parallel()

		opts := CreateStreamlitOptions{
			Name: NewSchemaObjectIdentifier("DB", "SCH", "APP"),
		}
		assert.NoError(t, opts.Validate())
	})

	t.Run("MissingName", func(t *testing.T) {
		t.Parallel()

		opts := CreateStreamlitOptions{}
		err := opts.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "name is required")
	})
}

func TestBuildAlterStreamlitStatements(t *testing.T) {
	t.Parallel()

	name := NewSchemaObjectIdentifier("DB", "SCH", "MY_APP")

	t.Run("NoChanges", func(t *testing.T) {
		t.Parallel()

		opts := AlterStreamlitOptions{Name: name}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		assert.Empty(t, stmts)
	})

	t.Run("SetMainFile", func(t *testing.T) {
		t.Parallel()

		mf := "new_app.py"
		opts := AlterStreamlitOptions{Name: name, MainFile: &mf}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		require.Len(t, stmts, 1)
		assert.Contains(t, stmts[0], "SET")
		assert.Contains(t, stmts[0], "MAIN_FILE = 'new_app.py'")
	})

	t.Run("SetQueryWarehouse", func(t *testing.T) {
		t.Parallel()

		wh := "NEW_WH"
		opts := AlterStreamlitOptions{Name: name, QueryWarehouse: &wh}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		require.Len(t, stmts, 1)
		assert.Contains(t, stmts[0], `QUERY_WAREHOUSE = "NEW_WH"`)
	})

	t.Run("SetComment", func(t *testing.T) {
		t.Parallel()

		c := "Updated description"
		opts := AlterStreamlitOptions{Name: name, Comment: &c}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		require.Len(t, stmts, 1)
		assert.Contains(t, stmts[0], "COMMENT = 'Updated description'")
	})

	t.Run("SetTitle", func(t *testing.T) {
		t.Parallel()

		title := "New Title"
		opts := AlterStreamlitOptions{Name: name, Title: &title}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		require.Len(t, stmts, 1)
		assert.Contains(t, stmts[0], "TITLE = 'New Title'")
	})

	t.Run("SetExternalAccessIntegrations", func(t *testing.T) {
		t.Parallel()

		eais := []string{"INT_X", "INT_Y"}
		opts := AlterStreamlitOptions{Name: name, ExternalAccessIntegrations: &eais}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		require.Len(t, stmts, 1)
		assert.Contains(t, stmts[0], `EXTERNAL_ACCESS_INTEGRATIONS = ("INT_X", "INT_Y")`)
	})

	t.Run("MixedOperations", func(t *testing.T) {
		t.Parallel()

		mf := "main.py"
		wh := "WH"
		comment := "new comment"
		opts := AlterStreamlitOptions{
			Name:           name,
			MainFile:       &mf,
			QueryWarehouse: &wh,
			Comment:        &comment,
			UnsetFields:    []string{"TITLE"},
		}
		stmts, err := buildAlterStreamlitStatements(opts)
		require.NoError(t, err)
		// 1 SET statement + 1 UNSET statement
		assert.Len(t, stmts, 2)
		assert.Contains(t, stmts[0], "SET")
		assert.Contains(t, stmts[1], "UNSET TITLE")
		assert.NotContains(t, stmts[1], "NULL")
	})
}

func TestAlterStreamlitOptions_HasChanges(t *testing.T) {
	t.Parallel()

	t.Run("NoChanges", func(t *testing.T) {
		t.Parallel()

		opts := AlterStreamlitOptions{Name: NewSchemaObjectIdentifier("DB", "SCH", "APP")}
		assert.False(t, opts.HasChanges())
	})

	t.Run("WithMainFile", func(t *testing.T) {
		t.Parallel()

		mf := "app.py"
		opts := AlterStreamlitOptions{MainFile: &mf}
		assert.True(t, opts.HasChanges())
	})

	t.Run("WithQueryWarehouse", func(t *testing.T) {
		t.Parallel()

		wh := "WH"
		opts := AlterStreamlitOptions{QueryWarehouse: &wh}
		assert.True(t, opts.HasChanges())
	})

	t.Run("WithComment", func(t *testing.T) {
		t.Parallel()

		c := "test"
		opts := AlterStreamlitOptions{Comment: &c}
		assert.True(t, opts.HasChanges())
	})

	t.Run("WithTitle", func(t *testing.T) {
		t.Parallel()

		title := "t"
		opts := AlterStreamlitOptions{Title: &title}
		assert.True(t, opts.HasChanges())
	})

	t.Run("WithExternalAccessIntegrations", func(t *testing.T) {
		t.Parallel()

		eais := []string{"INT"}
		opts := AlterStreamlitOptions{ExternalAccessIntegrations: &eais}
		assert.True(t, opts.HasChanges())
	})

	t.Run("WithUnsetFields", func(t *testing.T) {
		t.Parallel()

		opts := AlterStreamlitOptions{UnsetFields: []string{"COMMENT"}}
		assert.True(t, opts.HasChanges())
	})
}

func TestAlterStreamlitOptions_Validate(t *testing.T) {
	t.Parallel()

	t.Run("Valid", func(t *testing.T) {
		t.Parallel()

		mf := "app.py"
		opts := AlterStreamlitOptions{
			Name:     NewSchemaObjectIdentifier("DB", "SCH", "APP"),
			MainFile: &mf,
		}
		assert.NoError(t, opts.Validate())
	})

	t.Run("MissingName", func(t *testing.T) {
		t.Parallel()

		opts := AlterStreamlitOptions{}
		assert.Error(t, opts.Validate())
	})
}

func TestStreamlitVersionEvidence(t *testing.T) {
	t.Parallel()
	const private = "snow://private-canary/path"
	revision := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name    string
		row     *sqlmock.Rows
		state   api.StreamlitVersionState
		runtime api.StreamlitRuntime
		commit  string
	}{
		{"last commit only", sqlmock.NewRows([]string{"last_version_git_commit_hash", "last_version_location_uri"}).AddRow(revision, private), api.StreamlitVersionUnknown, api.StreamlitRuntimeUnknown, revision},
		{"null live marker", sqlmock.NewRows([]string{"live_version_location_uri", "default_version_location_uri", "runtime_name"}).AddRow(nil, private, "SYSTEM$WAREHOUSE_RUNTIME"), api.StreamlitVersionUnknown, api.StreamlitRuntimeWarehouse, ""},
		{"empty live marker", sqlmock.NewRows([]string{"live_version_location_uri", "runtime_name"}).AddRow(" ", private), api.StreamlitVersionUnknown, api.StreamlitRuntimeUnknown, ""},
		{"live", sqlmock.NewRows([]string{"live_version_location_uri", "last_version_source_location_uri", "last_version_git_commit_hash", "runtime_name"}).AddRow(private, private, revision, "SYSTEM$WAREHOUSE_RUNTIME"), api.StreamlitLivePresent, api.StreamlitRuntimeWarehouse, revision},
		{"legacy", sqlmock.NewRows([]string{"root_location", "last_version_git_commit_hash"}).AddRow(private, private), api.StreamlitVersionUnknown, api.StreamlitRuntimeLegacyRoot, ""},
		{"container", sqlmock.NewRows([]string{"runtime_name", "import_urls", "external_access_secrets"}).AddRow("SYSTEM$ST_CONTAINER_RUNTIME_PY3_11", private, private), api.StreamlitVersionUnknown, api.StreamlitRuntimeContainer, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := scanStreamlitDescribeOutput(showRows(t, tc.row))
			require.NoError(t, err)
			assert.Equal(t, tc.state, got.VersionState)
			assert.Equal(t, tc.runtime, got.Runtime)
			assert.Equal(t, tc.commit, got.LastVersionGitCommitHash)
			public, err := json.Marshal(got)
			require.NoError(t, err)
			assert.NotContains(t, string(public), "private-canary")
		})
	}
}

func TestStreamlitObservationDoesNotActivate(t *testing.T) {
	t.Parallel()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery(`SHOW STREAMLITS LIKE 'Sales' IN SCHEMA "Db"."S"`).
		WillReturnRows(sqlmock.NewRows([]string{"name", "database_name", "schema_name", "url_id", "owner"}).
			AddRow("Sales", "Db", "S", "private-canary", "ACCOUNTADMIN"))
	mock.ExpectQuery(`DESCRIBE STREAMLIT "Db"."S"."Sales"`).
		WillReturnRows(sqlmock.NewRows([]string{"name", "last_version_git_commit_hash", "live_version_location_uri", "external_access_integrations"}).
			AddRow("Sales", strings.Repeat("f", 40), nil, "Egress"))
	obs, err := NewStreamlitClient(&Client{db: db}).Observe(t.Context(), NewSchemaObjectIdentifier("Db", "S", "Sales"))
	require.NoError(t, err)
	require.True(t, obs.Exists)
	require.Equal(t, api.StreamlitVersionUnknown, obs.DescribeOutput.VersionState)
	public, err := json.Marshal(obs)
	require.NoError(t, err)
	require.NotContains(t, string(public), "private-canary")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStreamlitInvalidSource(t *testing.T) {
	t.Parallel()
	name := NewSchemaObjectIdentifier("Db", "S", "Sales")
	for _, source := range []string{"https://private-canary", "@~/private-canary", "@stage/private-canary?token=value", ""} {
		err := (&CreateStreamlitOptions{Name: name, From: &source}).Validate()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private-canary")
	}
	for _, filename := range []string{"../App.py", "path/App.py", "https://private-canary", ""} {
		require.Error(t, (&CreateStreamlitOptions{Name: name, MainFile: &filename}).Validate())
		require.Error(t, (&AlterStreamlitOptions{Name: name, MainFile: &filename}).Validate())
	}
}

func TestStreamlitSupportedResets(t *testing.T) {
	t.Parallel()
	id := NewSchemaObjectIdentifier("Db", "S", "Sales")
	_, err := buildAlterStreamlitStatements(AlterStreamlitOptions{Name: id, UnsetFields: []string{"MAIN_FILE"}})
	require.Error(t, err)
	_, err = buildAlterStreamlitStatements(AlterStreamlitOptions{Name: id, Title: new("A"), UnsetFields: []string{"TITLE"}})
	require.Error(t, err)
	sql, err := buildAlterStreamlitStatements(AlterStreamlitOptions{Name: id, UnsetFields: []string{"COMMENT", "TITLE"}})
	require.NoError(t, err)
	require.Equal(t, []string{`ALTER STREAMLIT "Db"."S"."Sales" UNSET COMMENT, TITLE`}, sql)
}

func TestStreamlitMetadataProjection(t *testing.T) {
	t.Parallel()
	row := sqlmock.NewRows([]string{"name", "external_access_integrations", "external_access_secrets", "root_location", "runtime_name"}).
		AddRow("Sales", `["https://private-canary"]`, `["private-canary"]`, nil, "SYSTEM$WAREHOUSE_RUNTIME")
	got, err := scanStreamlitDescribeOutput(showRows(t, row))
	require.NoError(t, err)
	assert.Equal(t, api.StreamlitAccessSecrets, got.ExternalAccessState)
	public, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(public), "private-canary")
	assert.Equal(t, api.StreamlitRuntimeWarehouse, got.Runtime)
}

func TestStreamlitNetworkEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		integrations, secrets string
		state                 api.StreamlitAccessState
		names                 []string
	}{
		{"[]", "[ ]", api.StreamlitAccessNone, nil},
		{"[]", "{}", api.StreamlitAccessNone, nil},
		{"[]", "", api.StreamlitAccessUnknown, nil},
		{"", "[]", api.StreamlitAccessUnknown, nil},
		{"NULL", "[]", api.StreamlitAccessUnknown, nil},
		{"[]", "null", api.StreamlitAccessUnknown, nil},
		{"[]", "[private-canary]", api.StreamlitAccessUnknown, nil},
		{`["Egress","Egress"]`, "[]", api.StreamlitAccessUnknown, nil},
		{`["https://private-canary"]`, "[]", api.StreamlitAccessUnknown, nil},
		{"e2, e1", "[]", api.StreamlitAccessIntegrations, []string{"e1", "e2"}},
		{`["e2","E1"]`, "[]", api.StreamlitAccessIntegrations, []string{"E1", "e2"}},
		{`["Egress"]`, `{"alias":"private-canary"}`, api.StreamlitAccessSecrets, nil},
	} {
		state, names := streamlitAccess(tc.integrations, tc.secrets)
		assert.Equal(t, tc.state, state)
		assert.Equal(t, tc.names, names)
	}
}
