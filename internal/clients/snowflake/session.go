package snowflake

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync/atomic"
)

// SessionIdentity is measured on the physical connection. The configured
// account may be a locator, an organization name or a routing alias.
type SessionIdentity struct{ Account, Region, Role, User string }
type sessionConnector struct {
	driver.Connector
	role  string
	first atomic.Pointer[SessionIdentity]
}

const identityQuery = "SELECT CURRENT_ACCOUNT(), CURRENT_REGION(), CURRENT_ROLE(), CURRENT_USER()"

var errUnverifiedSession = errors.New("unable to verify Snowflake session identity and role")

func (c *sessionConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	id, err := inspectSession(ctx, conn)
	if err == nil && (c.role == "" || id.Role == c.role || id.Role == strings.ToUpper(c.role)) {
		c.first.CompareAndSwap(nil, &id)
		if *c.first.Load() == id {
			return conn, nil
		}
	}
	_ = conn.Close()
	return nil, errUnverifiedSession
}

func inspectSession(ctx context.Context, conn driver.Conn) (identity SessionIdentity, failure error) {
	session, ok := conn.(interface {
		driver.ExecerContext
		driver.QueryerContext
	})
	if !ok {
		return SessionIdentity{}, errUnverifiedSession
	}
	for _, q := range []string{"USE SECONDARY ROLES NONE", "ALTER SESSION SET QUOTED_IDENTIFIERS_IGNORE_CASE = FALSE"} {
		if _, err := session.ExecContext(ctx, q, nil); err != nil {
			return SessionIdentity{}, errUnverifiedSession
		}
	}
	rows, err := session.QueryContext(ctx, identityQuery, nil)
	if err != nil {
		return SessionIdentity{}, errUnverifiedSession
	}
	defer func() {
		if err := rows.Close(); err != nil {
			failure = errUnverifiedSession
		}
	}()
	var values [4]driver.Value
	if len(rows.Columns()) != len(values) || rows.Next(values[:]) != nil {
		return SessionIdentity{}, errUnverifiedSession
	}
	var id SessionIdentity
	for i, dst := range []*string{&id.Account, &id.Region, &id.Role, &id.User} {
		switch value := values[i].(type) {
		case string:
			*dst = value
		case []byte:
			*dst = string(value)
		}
		if *dst == "" {
			return SessionIdentity{}, errUnverifiedSession
		}
	}
	if !errors.Is(rows.Next(values[:]), io.EOF) {
		return SessionIdentity{}, errUnverifiedSession
	}
	return id, nil
}

// SessionIdentity waits for initial connection setup once per pool. Every
// replacement connection is checked before database/sql may dispatch work.
func (c *Client) SessionIdentity(ctx context.Context) (SessionIdentity, error) {
	if c.sessions == nil {
		return SessionIdentity{}, errUnverifiedSession
	}
	if c.sessions.first.Load() == nil {
		conn, err := c.db.Conn(ctx)
		if err != nil {
			return SessionIdentity{}, err
		}
		if err := conn.Close(); err != nil {
			return SessionIdentity{}, err
		}
	}
	if id := c.sessions.first.Load(); id != nil {
		return *id, nil
	}
	return SessionIdentity{}, errUnverifiedSession
}
