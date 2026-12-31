package snowflake

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"

	"github.com/snowflakedb/gosnowflake/v2"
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
const errCodeRoleRestricted = 3107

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
	query := identityQuery
	var fields [5]driver.Value
	values := fields[:4]
	if _, err := session.ExecContext(ctx, "USE SECONDARY ROLES NONE", nil); err != nil {
		// Role-restricted tokens can forbid USE. Require evidence on this
		// connection that no secondary roles are requested or active.
		var sfErr *gosnowflake.SnowflakeError
		if !errors.As(err, &sfErr) || sfErr.Number != errCodeRoleRestricted || sfErr.SQLState != "42501" {
			return SessionIdentity{}, errUnverifiedSession
		}
		query += ", CURRENT_SECONDARY_ROLES()"
		values = fields[:]
	}
	if _, err := session.ExecContext(ctx, "ALTER SESSION SET QUOTED_IDENTIFIERS_IGNORE_CASE = FALSE", nil); err != nil {
		return SessionIdentity{}, errUnverifiedSession
	}
	rows, err := session.QueryContext(ctx, query, nil)
	if err != nil {
		return SessionIdentity{}, errUnverifiedSession
	}
	defer func() {
		if err := rows.Close(); err != nil {
			failure = errUnverifiedSession
		}
	}()
	if len(rows.Columns()) != len(values) || rows.Next(values) != nil {
		return SessionIdentity{}, errUnverifiedSession
	}
	if len(values) == 5 && !secondaryRolesDisabled(values[4]) {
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
	if !errors.Is(rows.Next(values), io.EOF) {
		return SessionIdentity{}, errUnverifiedSession
	}
	return id, nil
}

func secondaryRolesDisabled(value driver.Value) bool {
	raw, ok := value.(string)
	var secondary struct{ Roles, Value *string }
	return ok && json.Unmarshal([]byte(raw), &secondary) == nil &&
		secondary.Roles != nil && *secondary.Roles == "" &&
		secondary.Value != nil && (*secondary.Value == "" || *secondary.Value == "NONE")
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
