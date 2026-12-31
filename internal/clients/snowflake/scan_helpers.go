package snowflake

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// parseInt32 parses a string to int32.
func parseInt32(s string) (int32, bool) {
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0, false
	}

	return int32(v), true
}

// sqlString extracts a string from a sql.Rows column value.
func sqlString(v interface{}) string {
	if v == nil {
		return ""
	}

	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	case *sql.NullString:
		if s.Valid {
			return s.String
		}

		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

// scanDescribeKeyValue scans DESCRIBE output into a key-value map.
// It dynamically reads column names and looks for common patterns:
//   - "property" + "property_value" (DESCRIBE INTEGRATION)
//   - "name" + "value" (DESCRIBE NETWORK RULE, DESCRIBE PASSWORD POLICY)
//
// This is column-count agnostic and works for any DESCRIBE result format.
func scanDescribeKeyValue(rows *sql.Rows) (map[string]string, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("reading describe columns: %w", err)
	}

	// Determine key/value column indices from column names.
	keyIdx, valIdx := -1, -1

	for i, col := range cols {
		lc := strings.ToLower(col)

		switch lc {
		case "property", "name":
			if keyIdx == -1 {
				keyIdx = i
			}
		case "property_value", "value":
			if valIdx == -1 {
				valIdx = i
			}
		}
	}

	// Require explicit column name matches — no silent fallback.
	if keyIdx == -1 || valIdx == -1 {
		return nil, fmt.Errorf("cannot determine key/value columns from: %v", cols)
	}

	result := make(map[string]string)

	for rows.Next() {
		values := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))

		for i := range values {
			ptrs[i] = &values[i]
		}

		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("scanning describe row: %w", err)
		}

		if values[keyIdx].Valid && values[valIdx].Valid {
			result[values[keyIdx].String] = values[valIdx].String
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating describe rows: %w", err)
	}

	return result, nil
}

// A SHOW command can truncate results at 10,000 rows. At the limit we
// cannot establish uniqueness, even if a candidate has already been seen.
const showResultLimit = 10_000

// ErrInconclusiveObservation indicates that a SHOW result did not establish
// a single exact identity. It must not be interpreted as a missing object.
var ErrInconclusiveObservation = errors.New("inconclusive Snowflake observation")

// ScanShowOutput selects an exact case-sensitive name from an account-level
// SHOW. LIKE is only a case-insensitive candidate filter.
func ScanShowOutput[T any](rows *sql.Rows, name string, mapFn func(map[string]string) (*T, error)) (*T, error) {
	return scanScopedShowOutput(rows, NewAccountObjectIdentifier(name), mapFn)
}

func scanScopedShowOutput[T any](rows *sql.Rows, id ObjectIdentifier, mapFn func(map[string]string) (*T, error)) (*T, error) {
	row, err := scanShowRow(rows, id, nil)
	if err != nil {
		return nil, err
	}
	return mapFn(row)
}

// scanShowRow consumes the complete result before exposing any candidate.
// Reuse scan buffers, allocating a map only for rows with the requested name.
// A scoped query returning a different parent is inconsistent, not evidence
// that the requested object is absent.
func scanShowRow(rows *sql.Rows, id ObjectIdentifier, match func(map[string]string) (bool, error)) (map[string]string, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("%w: reading columns: %w", ErrInconclusiveObservation, err)
	}
	names := make(map[string]int, len(cols))
	values := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i, col := range cols {
		if _, duplicate := names[col]; duplicate {
			return nil, fmt.Errorf("%w: duplicate column %q", ErrInconclusiveObservation, col)
		}
		names[col] = i
		ptrs[i] = &values[i]
	}
	nameIndex, ok := names["name"]
	if !ok {
		return nil, fmt.Errorf("%w: missing name column", ErrInconclusiveObservation)
	}
	database, dbScoped := id.(interface{ DatabaseName() string })
	schema, schemaScoped := id.(interface{ SchemaName() string })
	dbIndex, hasDB := names["database_name"]
	if !hasDB {
		dbIndex, hasDB = names["catalog_name"]
	}
	schemaIndex, hasSchema := names["schema_name"]
	if dbScoped && !hasDB || schemaScoped && !hasSchema {
		return nil, fmt.Errorf("%w: missing parent columns for %s", ErrInconclusiveObservation, id)
	}

	var candidate map[string]string
	count := 0
	for rows.Next() {
		count++
		if count >= showResultLimit {
			return nil, fmt.Errorf("%w: SHOW reached %d rows", ErrInconclusiveObservation, showResultLimit)
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("%w: scanning row: %w", ErrInconclusiveObservation, err)
		}
		if !values[nameIndex].Valid || values[nameIndex].String == "" {
			return nil, fmt.Errorf("%w: empty name column", ErrInconclusiveObservation)
		}
		if values[nameIndex].String != id.Name() {
			continue
		}
		if dbScoped && values[dbIndex].String != database.DatabaseName() ||
			schemaScoped && values[schemaIndex].String != schema.SchemaName() {
			return nil, fmt.Errorf("%w: unexpected parent scope for %s", ErrInconclusiveObservation, id)
		}
		row := make(map[string]string, len(cols))
		for i, col := range cols {
			if values[i].Valid {
				row[col] = values[i].String
			}
		}
		if match != nil {
			ok, err := match(row)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		if candidate != nil {
			return nil, fmt.Errorf("%w: duplicate exact match for %s", ErrInconclusiveObservation, id)
		}
		candidate = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: iterating rows: %w", ErrInconclusiveObservation, err)
	}
	if rows.NextResultSet() {
		return nil, fmt.Errorf("%w: multiple SHOW result sets", ErrInconclusiveObservation)
	}
	if candidate == nil {
		return nil, ErrObjectNotFound
	}
	return candidate, nil
}

// ScanParameters is a generic helper that scans SHOW PARAMETERS output rows
// into a target struct. Each row represents a key/value parameter pair.
// The processFn receives the target struct pointer along with the uppercase
// key and string value, allowing resource-specific field assignments.
//
// This eliminates the repeated boilerplate of reading columns, scanning into
// NullStrings, building a colMap, extracting key/value, and handling row errors
// across the 4 scanXxxParameters functions (database, schema, warehouse, task).
func ScanParameters[T any](rows *sql.Rows, processFn func(params *T, key, value string)) (*T, error) {
	var params T

	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("reading columns: %w", err)
	}

	for rows.Next() {
		values := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))

		for i := range values {
			ptrs[i] = &values[i]
		}

		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("scanning parameter row: %w", err)
		}

		colMap := make(map[string]string, len(cols))
		for i, col := range cols {
			if values[i].Valid {
				colMap[col] = values[i].String
			}
		}

		key := strings.ToUpper(colMap["key"])
		val := colMap["value"]

		processFn(&params, key, val)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating parameter rows: %w", err)
	}

	return &params, nil
}

type callableKind int

const (
	storedProcedure callableKind = iota
	userFunction
	externalFunction
)

// SHOW USER FUNCTIONS includes external functions. Name and argument types
// identify the overload. A same-signature row of another kind cannot be adopted.
func scanCallableRow(rows *sql.Rows, id SchemaObjectIdentifier, argTypes []string, kind callableKind) (map[string]string, error) {
	return scanShowRow(rows, id, func(row map[string]string) (bool, error) {
		matches, err := matchProcedureArgTypes(row["arguments"], id.Name(), argTypes)
		if err != nil || !matches {
			return false, err
		}
		if kind != storedProcedure {
			flag := row["is_external_function"]
			if kind == userFunction && flag != "N" || kind == externalFunction && flag != "Y" {
				return false, fmt.Errorf("%w: unexpected function kind for %s", ErrInconclusiveObservation, id)
			}
		}
		return true, nil
	})
}

// matchProcedureArgTypes parses the leading name(args) in SHOW output.
// Parentheses and commas inside a type such as NUMBER(12,2) belong to
// that argument. Only the type keywords are case insensitive.
func matchProcedureArgTypes(arguments, name string, want []string) (bool, error) {
	body, ok := strings.CutPrefix(arguments, name+"(")
	if !ok {
		body, ok = strings.CutPrefix(arguments, quoteIdentifier(name)+"(")
	}
	if !ok {
		return false, fmt.Errorf("%w: missing or inconsistent routine signature", ErrInconclusiveObservation)
	}
	start, depth, count := 0, 0, 0
	matched := true
	for i, ch := range body {
		switch {
		case ch == '(':
			depth++
		case ch == ')' && depth > 0:
			depth--
		case depth == 0 && (ch == ',' || ch == ')'):
			arg := strings.TrimSpace(body[start:i])
			if arg == "" {
				if start == 0 && ch == ')' {
					return len(want) == 0, nil
				}
				return false, fmt.Errorf("%w: empty argument type", ErrInconclusiveObservation)
			}
			if count >= len(want) || !strings.EqualFold(arg, strings.TrimSpace(want[count])) {
				matched = false
			}
			count++
			if ch == ')' {
				return matched && count == len(want), nil
			}
			start = i + 1
		}
	}
	return false, fmt.Errorf("%w: unterminated routine signature", ErrInconclusiveObservation)
}
