package snowflake

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/snowflakedb/gosnowflake/v2"
	"github.com/stretchr/testify/require"
)

type stubConnector struct {
	driver.Connector
	next *sessionConn
}

func (s *stubConnector) Connect(context.Context) (driver.Conn, error) { return s.next, nil }

type sessionConn struct {
	driver.Conn
	calls        []string
	values       []driver.Value
	closed       bool
	setupErr     error
	secondaryErr error
}

func (s *sessionConn) Close() error { s.closed = true; return nil }
func (s *sessionConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	s.calls = append(s.calls, q)
	if q == "USE SECONDARY ROLES NONE" && s.secondaryErr != nil {
		return nil, s.secondaryErr
	}
	return driver.RowsAffected(0), s.setupErr
}
func (s *sessionConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	s.calls = append(s.calls, q)
	return &identityRow{s.values}, nil
}

type identityRow struct{ values []driver.Value }

func (r *identityRow) Columns() []string {
	return []string{"account", "region", "role", "user", "secondary"}[:len(r.values)]
}
func (r *identityRow) Close() error { return nil }
func (r *identityRow) Next(dst []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dst, r.values)
	r.values = nil
	return nil
}

func TestSessionReplacement(t *testing.T) {
	base := &stubConnector{}
	c := &sessionConnector{Connector: base, role: "APP"}
	for _, tc := range []struct {
		account, region, role, user string
		ok                          bool
	}{
		{"A", "R", "APP", "SVC", true}, {"B", "R", "APP", "SVC", false}, {"A", "B", "APP", "SVC", false},
		{"A", "R", "ADMIN", "SVC", false}, {"A", "R", "APP", "OTHER", false}, {"A", "R", "APP", "SVC", true},
	} {
		next := &sessionConn{values: []driver.Value{tc.account, tc.region, tc.role, tc.user}}
		base.next = next
		_, err := c.Connect(t.Context())
		require.Equal(t, tc.ok, err == nil)
		require.Equal(t, !tc.ok, next.closed)
		require.Equal(t, []string{"USE SECONDARY ROLES NONE", "ALTER SESSION SET QUOTED_IDENTIFIERS_IGNORE_CASE = FALSE", identityQuery}, next.calls)
	}
	base.next = &sessionConn{setupErr: errors.New("secret-canary")}
	_, err := c.Connect(t.Context())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret-canary")
	require.True(t, base.next.closed)
}

func TestRoleRestrictedSession(t *testing.T) {
	locked := &gosnowflake.SnowflakeError{Number: 3107, SQLState: "42501"}
	const empty = `{"roles":"","value":""}`
	for _, tc := range []struct {
		name             string
		secondary        driver.Value
		useErr, alterErr error
		accept           bool
	}{
		{"restricted token", empty, locked, nil, true},
		{"none", `{"roles":"","value":"NONE"}`, locked, nil, true},
		{"active", `{"roles":"OTHER","value":""}`, locked, nil, false},
		{"all requested", `{"roles":"","value":"ALL"}`, locked, nil, false},
		{"missing", `{}`, locked, nil, false},
		{"null", `{"roles":null,"value":""}`, locked, nil, false},
		{"malformed", "{", locked, nil, false},
		{"no result", nil, locked, nil, false},
		{"unrelated denial", empty, &gosnowflake.SnowflakeError{Number: 3001, SQLState: "42501"}, nil, false},
		{"alter denied", empty, locked, locked, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &sessionConn{values: []driver.Value{"A", "R", "APP", "SVC", tc.secondary}, secondaryErr: tc.useErr, setupErr: tc.alterErr}
			c := &sessionConnector{Connector: &stubConnector{next: conn}, role: "APP"}
			_, err := c.Connect(t.Context())
			if tc.accept {
				require.NoError(t, err)
				require.Equal(t, identityQuery+", CURRENT_SECONDARY_ROLES()", conn.calls[2])
			} else {
				require.ErrorIs(t, err, errUnverifiedSession)
				require.True(t, conn.closed)
				require.Nil(t, c.first.Load())
			}
		})
	}
}
