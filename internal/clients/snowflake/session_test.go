package snowflake

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

type stubConnector struct {
	driver.Connector
	next *sessionConn
}

func (s *stubConnector) Connect(context.Context) (driver.Conn, error) { return s.next, nil }

type sessionConn struct {
	driver.Conn
	calls    []string
	values   []driver.Value
	closed   bool
	setupErr error
}

func (s *sessionConn) Close() error { s.closed = true; return nil }
func (s *sessionConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	s.calls = append(s.calls, q)
	return driver.RowsAffected(0), s.setupErr
}
func (s *sessionConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	s.calls = append(s.calls, q)
	return &identityRow{s.values}, nil
}

type identityRow struct{ values []driver.Value }

func (r *identityRow) Columns() []string { return []string{"account", "region", "role", "user"} }
func (r *identityRow) Close() error      { return nil }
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
