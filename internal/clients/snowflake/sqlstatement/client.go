// Package sqlstatement provides a Snowflake client for SQLStatement resources.
// Unlike other Snowflake clients that map to specific DDL objects, this client executes
// user-provided SQL verbatim. The observe/execute/revert SQL strings come
// directly from the CRD spec.
package sqlstatement

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/snowflakedb/gosnowflake/v2"

	"github.com/hupe1980/snowplane/internal/clients/snowflake"
)

// Observation carries the result of running the observe SQL.
type Observation struct {
	// Exists is true when the observe query returned rows matching all expectations.
	Exists bool

	// RowCount is the number of rows returned by the observe query.
	RowCount int32

	// Matched indicates whether all expectations were satisfied.
	Matched bool
}

// Expectation mirrors the CRD's SQLStatementExpectation type.
type Expectation struct {
	Column string
	Value  string
}

// Client wraps a SQLExecutor to provide execute/revert/observe operations
// for SQLStatement resources.
type Client struct {
	exec snowflake.SQLExecutor
}

// NewClient creates a new SQLStatement client.
func NewClient(exec snowflake.SQLExecutor) *Client {
	return &Client{exec: exec}
}

// Let Snowflake parse quoting, comments and scripting blocks. Pin the
// statement count even when the session permits batches.
func (c *Client) run(ctx context.Context, action, statement string) error {
	ctx = gosnowflake.WithMultiStatement(ctx, 1)
	if _, err := c.exec.Exec(ctx, statement); err != nil {
		return fmt.Errorf("%s SQL statement: %w", action, err)
	}
	return nil
}

// Execute submits one statement without splitting the SQL text.
func (c *Client) Execute(ctx context.Context, statement string) error {
	return c.run(ctx, "executing", statement)
}

// Revert submits one cleanup statement.
func (c *Client) Revert(ctx context.Context, statement string) error {
	return c.run(ctx, "reverting", statement)
}

// Observe runs the observe SQL and checks expectations against the result set.
// When observeSQL is empty, returns a non-existing observation.
func (c *Client) Observe(ctx context.Context, observeSQL string, expectations []Expectation) (*Observation, error) {
	if observeSQL == "" {
		return &Observation{Exists: false}, nil
	}

	ctx = gosnowflake.WithMultiStatement(ctx, 1)
	rows, err := c.exec.Query(ctx, observeSQL)
	if err != nil {
		return nil, fmt.Errorf("observe query: %w", err)
	}

	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("reading observe query columns: %w", err)
	}

	var rowCount int32

	matched := false

	for rows.Next() {
		rowCount++
		if matched || len(expectations) == 0 {
			matched = true
			continue
		}

		// Build a map of column → value for this row.
		rowValues, err := scanRowToMap(columns, rows)
		if err != nil {
			return nil, fmt.Errorf("scanning observe row %d: %w", rowCount, err)
		}

		// Check if this row satisfies all expectations.
		if matchesAllExpectations(rowValues, expectations) {
			matched = true
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating observe rows: %w", err)
	}

	return &Observation{
		Exists:   rowCount > 0 && matched,
		RowCount: rowCount,
		Matched:  matched,
	}, nil
}

// scanRowToMap scans a single row into a map[column]value.
func scanRowToMap(columns []string, rows *sql.Rows) (map[string]string, error) {
	vals := make([]sql.NullString, len(columns))
	ptrs := make([]any, len(columns))

	for i := range vals {
		ptrs[i] = &vals[i]
	}

	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}

	m := make(map[string]string, len(columns))

	for i, col := range columns {
		if vals[i].Valid {
			m[strings.ToUpper(col)] = vals[i].String
		}
	}

	return m, nil
}

// matchesAllExpectations checks whether a row satisfies all expectations.
func matchesAllExpectations(row map[string]string, expectations []Expectation) bool {
	for _, exp := range expectations {
		val, ok := row[strings.ToUpper(exp.Column)]
		if !ok {
			return false
		}

		if !strings.EqualFold(val, exp.Value) {
			return false
		}
	}

	return true
}

// HashSQL returns the hex-encoded SHA-256 hash of a SQL string.
// Used to detect spec.execute changes that require re-execution.
func HashSQL(sql string) string {
	h := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(h[:])
}
