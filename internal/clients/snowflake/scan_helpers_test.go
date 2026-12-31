package snowflake

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	gosnowflake "github.com/snowflakedb/gosnowflake/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanDescribeKeyValue(t *testing.T) {
	t.Parallel()

	t.Run("PropertyColumns", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()

		cols := sqlmock.NewRows([]string{"property", "property_value", "extra"}).
			AddRow("TYPE", "STANDARD", "desc")
		mock.ExpectQuery("DESCRIBE").WillReturnRows(cols)

		rows, err := db.Query("DESCRIBE WAREHOUSE")
		require.NoError(t, err)

		result, err := scanDescribeKeyValue(rows)
		require.NoError(t, err)
		assert.Equal(t, "STANDARD", result["TYPE"])
	})

	t.Run("NameValueColumns", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()

		cols := sqlmock.NewRows([]string{"name", "value"}).
			AddRow("HOST_PORTS", "example.com:443")
		mock.ExpectQuery("DESCRIBE").WillReturnRows(cols)

		rows, err := db.Query("DESCRIBE NETWORK RULE")
		require.NoError(t, err)

		result, err := scanDescribeKeyValue(rows)
		require.NoError(t, err)
		assert.Equal(t, "example.com:443", result["HOST_PORTS"])
	})

	t.Run("UnknownColumnsReturnsError", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()

		cols := sqlmock.NewRows([]string{"foo", "bar"}).
			AddRow("x", "y")
		mock.ExpectQuery("DESCRIBE").WillReturnRows(cols)

		rows, err := db.Query("DESCRIBE SOMETHING")
		require.NoError(t, err)

		_, err = scanDescribeKeyValue(rows)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot determine key/value columns")
	})

	t.Run("MultipleRows", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()

		cols := sqlmock.NewRows([]string{"property", "property_value"}).
			AddRow("TYPE", "STANDARD").
			AddRow("SIZE", "XSMALL").
			AddRow("STATE", "STARTED")
		mock.ExpectQuery("DESCRIBE").WillReturnRows(cols)

		rows, err := db.Query("DESCRIBE WAREHOUSE")
		require.NoError(t, err)

		result, err := scanDescribeKeyValue(rows)
		require.NoError(t, err)
		assert.Equal(t, "STANDARD", result["TYPE"])
		assert.Equal(t, "XSMALL", result["SIZE"])
		assert.Equal(t, "STARTED", result["STATE"])
	})
}

func TestScanShowOutputExactIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		rows    *sqlmock.Rows
		want    string
		missing bool
	}{
		{"case neighbor first", sqlmock.NewRows([]string{"name"}).AddRow("SALES").AddRow("Sales"), "Sales", false},
		{"case neighbor last", sqlmock.NewRows([]string{"name"}).AddRow("Sales").AddRow("SALES"), "Sales", false},
		{"only neighbor", sqlmock.NewRows([]string{"name"}).AddRow("SALES"), "", true},
		{"empty result", sqlmock.NewRows([]string{"name"}), "", true},
		{"literal wildcards", sqlmock.NewRows([]string{"name"}).AddRow("A0B").AddRow("A_%"), "A_%", false},
		{"duplicate match", sqlmock.NewRows([]string{"name"}).AddRow("Sales").AddRow("Sales"), "", false},
		{"late failure", sqlmock.NewRows([]string{"name"}).AddRow("Sales").AddRow("OTHER").RowError(1, errors.New("page failed")), "", false},
		{"missing column", sqlmock.NewRows([]string{"other"}), "", false},
		{"missing identity", sqlmock.NewRows([]string{"name"}).AddRow(nil), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectQuery("SHOW").WillReturnRows(tc.rows)
			rows, err := db.Query("SHOW")
			require.NoError(t, err)
			defer rows.Close()
			name := "Sales"
			if tc.want == "A_%" {
				name = tc.want
			}
			mapped := 0
			got, err := ScanShowOutput(rows, name, func(row map[string]string) (*string, error) {
				mapped++
				v := row["name"]
				return &v, nil
			})
			if tc.want == "" {
				require.Error(t, err)
				require.Equal(t, tc.missing, IsObjectNotFound(err))
				require.Nil(t, got)
				require.Zero(t, mapped, "do not publish a candidate before discovery is complete")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, *got)
			require.Equal(t, 1, mapped)
		})
	}
}

func showRows(t *testing.T, data ...*sqlmock.Rows) *sql.Rows {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery("SHOW").WillReturnRows(data...)
	rows, err := db.Query("SHOW")
	require.NoError(t, err)
	t.Cleanup(func() { _ = rows.Close() })
	return rows
}

func TestScanShowOutputIncomplete(t *testing.T) {
	t.Parallel()
	page := sqlmock.NewRows([]string{"name"}).AddRow("Sales")
	for range showResultLimit - 1 {
		page.AddRow("Neighbor")
	}
	second := sqlmock.NewRows([]string{"name"}).AddRow("Sales")
	first := sqlmock.NewRows([]string{"name"}).AddRow("Sales")
	for _, rows := range []*sql.Rows{showRows(t, page), showRows(t, first, second)} {
		got, err := scanDatabaseShowOutput(rows, "Sales")
		require.ErrorIs(t, err, ErrInconclusiveObservation)
		require.Nil(t, got)
	}
}

func TestScanShowOutputParentScope(t *testing.T) {
	t.Parallel()
	schema := NewDatabaseObjectIdentifier("Db", "Sales")
	row, err := scanSchemaShowOutput(showRows(t, sqlmock.NewRows([]string{"name", "database_name"}).
		AddRow("Sales", "Db")), schema)
	require.NoError(t, err)
	require.Equal(t, "Db", row.DatabaseName)

	table := NewSchemaObjectIdentifier("Db", "Sales", "Q_1%")
	for _, data := range []*sqlmock.Rows{
		sqlmock.NewRows([]string{"name"}),
		sqlmock.NewRows([]string{"name", "database_name"}).AddRow("Q_1%", "Db"),
		sqlmock.NewRows([]string{"name", "database_name", "schema_name"}).AddRow("Q_1%", "Db", "SALES"),
		sqlmock.NewRows([]string{"name", "database_name", "schema_name"}).AddRow("Q_1%", "DB", "Sales"),
	} {
		got, err := scanTableShowOutput(showRows(t, data), table)
		require.ErrorIs(t, err, ErrInconclusiveObservation)
		require.Nil(t, got)
	}
}

func TestScanShowOutputCallableOverloads(t *testing.T) {
	t.Parallel()
	id := NewSchemaObjectIdentifier("Db", "S", "Calc")
	cols := []string{"name", "catalog_name", "schema_name", "arguments", "is_external_function"}
	rows := sqlmock.NewRows(cols).
		AddRow("CALC", "Db", "S", "CALC(NUMBER) RETURN NUMBER", "N").
		AddRow("Calc", "Db", "S", "Calc(VARCHAR) RETURN VARCHAR", "N").
		AddRow("Calc", "Db", "S", "Calc(NUMBER) RETURN NUMBER", "N")
	got, err := scanFunctionShowOutput(showRows(t, rows), id, []string{"NUMBER"})
	require.NoError(t, err)
	require.Equal(t, "Calc(NUMBER) RETURN NUMBER", got.Arguments)
	wrongKind := sqlmock.NewRows(cols).AddRow("Calc", "Db", "S", "Calc() RETURN NUMBER", "N")
	_, err = scanExternalFunctionShowOutput(showRows(t, wrongKind), id, nil)
	require.ErrorIs(t, err, ErrInconclusiveObservation)
	ext := sqlmock.NewRows(cols).AddRow("Calc", "Db", "S", "Calc() RETURN NUMBER", "Y")
	external, err := scanExternalFunctionShowOutput(showRows(t, ext), id, nil)
	require.NoError(t, err)
	require.Equal(t, "Db", external.DatabaseName)
	duplicate := sqlmock.NewRows(cols).
		AddRow("Calc", "Db", "S", "Calc() RETURN NUMBER", nil).
		AddRow("Calc", "Db", "S", "Calc() RETURN VARCHAR", nil)
	_, err = scanProcedureShowOutput(showRows(t, duplicate), id, nil)
	require.ErrorIs(t, err, ErrInconclusiveObservation)
}

func TestPilotDiscoveryAndExclusiveCreation(t *testing.T) {
	t.Parallel()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	client := &Client{db: db}
	ctx := t.Context()
	name := NewAccountObjectIdentifier("Sales")
	sc := NewDatabaseObjectIdentifier("Db", "Sales")
	for _, tc := range []struct {
		showSQL   string
		createSQL string
		observe   func() error
		create    func() error
	}{
		{`SHOW DATABASES LIKE 'Sales'`, `CREATE DATABASE "Sales"`,
			func() error { _, err := NewDatabaseClient(client).Observe(ctx, name); return err },
			func() error { return NewDatabaseClient(client).Create(ctx, CreateDatabaseOptions{Name: name}) }},
		{`SHOW SCHEMAS LIKE 'Sales' IN DATABASE "Db"`, `CREATE SCHEMA "Db"."Sales"`,
			func() error { _, err := NewSchemaClient(client).Observe(ctx, sc); return err },
			func() error { return NewSchemaClient(client).Create(ctx, CreateSchemaOptions{Name: sc}) }},
		{`SHOW WAREHOUSES LIKE 'Sales'`, `CREATE WAREHOUSE "Sales"`,
			func() error { _, err := NewWarehouseClient(client).Observe(ctx, name); return err },
			func() error { return NewWarehouseClient(client).Create(ctx, CreateWarehouseOptions{Name: name}) }},
	} {
		mock.ExpectQuery(tc.showSQL).WillReturnError(&gosnowflake.SnowflakeError{Number: ErrCodeObjectNotExist})
		require.ErrorIs(t, tc.observe(), ErrObjectNotExistOrNotAuthorized)
		mock.ExpectExec(tc.createSQL).WillReturnError(&gosnowflake.SnowflakeError{Number: ErrCodeObjectAlreadyExists})
		require.ErrorIs(t, tc.create(), ErrObjectAlreadyExists)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShowOptionsAndWarehouseEvidence(t *testing.T) {
	db, err := scanDatabaseShowOutput(showRows(t, sqlmock.NewRows([]string{"name", "kind", "options"}).AddRow("Sales", "STANDARD", "TRANSIENT")), "Sales")
	require.NoError(t, err)
	require.True(t, HasOption(db.Options, "TRANSIENT"))
	require.True(t, HasOption("TRANSIENT, MANAGED ACCESS", "MANAGED ACCESS"))
	require.False(t, HasOption("NOT TRANSIENT", "TRANSIENT"))
	for _, rows := range []*sqlmock.Rows{
		sqlmock.NewRows([]string{"name", "auto_resume"}).AddRow("WH", "false"),
		sqlmock.NewRows([]string{"name", "auto_suspend"}).AddRow("WH", 0),
		sqlmock.NewRows([]string{"name", "auto_suspend", "auto_resume"}).AddRow("WH", "bad", "false"),
	} {
		_, err = scanWarehouseShowOutput(showRows(t, rows), "WH")
		require.ErrorIs(t, err, ErrInconclusiveObservation)
	}
	wh, err := scanWarehouseShowOutput(showRows(t, sqlmock.NewRows([]string{"name", "auto_suspend", "auto_resume"}).AddRow("WH", nil, "false")), "WH")
	require.NoError(t, err)
	require.False(t, wh.AutoResume)
	require.Zero(t, wh.AutoSuspend)
}
