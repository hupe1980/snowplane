package snowflake

import (
	"strings"

	"github.com/hupe1980/snowplane/internal/clients/snowflake/sqlbuilder"
)

// ObjectIdentifier is the interface all typed Snowflake identifiers implement.
type ObjectIdentifier interface {
	Name() string
	FullyQualifiedName() string
	String() string
}

// quoteIdentifier wraps a name in double quotes, escaping any embedded quotes.
func quoteIdentifier(name string) string {
	return sqlbuilder.QuoteIdentifier(name)
}

// ValidObjectIdentifier returns true when the identifier is non-nil and every
// component is a non-blank string.
func ValidObjectIdentifier(id ObjectIdentifier) bool {
	if id == nil {
		return false
	}
	switch v := id.(type) {
	case AccountObjectIdentifier:
		return strings.TrimSpace(v.name) != ""
	case DatabaseObjectIdentifier:
		return strings.TrimSpace(v.databaseName) != "" && strings.TrimSpace(v.name) != ""
	case SchemaObjectIdentifier:
		return strings.TrimSpace(v.databaseName) != "" && strings.TrimSpace(v.schemaName) != "" && strings.TrimSpace(v.name) != ""
	default:
		return false
	}
}

// ParseDatabaseNameFromFQN extracts the unquoted database name from a
// fully qualified identifier string such as `"MY_DB"`.
func ParseDatabaseNameFromFQN(fqn string) string {
	// Strip surrounding quotes and unescape doubled quotes.
	name := strings.TrimPrefix(fqn, `"`)
	name = strings.TrimSuffix(name, `"`)
	name = strings.ReplaceAll(name, `""`, `"`)

	return name
}

// SplitSchemaIdentifier parses a quoted "database"."schema" reference or a
// single schema name. Inside a quoted name, a doubled quote is literal, even
// next to a dot. Only an unescaped closing quote can end the database part.
func SplitSchemaIdentifier(fqn string) (database, schema string, qualified bool) {
	if strings.HasPrefix(fqn, `"`) {
		for i := 1; i < len(fqn); i++ {
			if fqn[i] != '"' {
				continue
			}
			if strings.HasPrefix(fqn[i:], `""`) {
				i++
				continue
			}
			if strings.HasPrefix(fqn[i:], `"."`) {
				return ParseDatabaseNameFromFQN(fqn[:i+1]), ParseDatabaseNameFromFQN(fqn[i+2:]), true
			}
			break
		}
	}
	return "", ParseDatabaseNameFromFQN(fqn), false
}

// ParseSchemaNameFromFQN returns the schema component of a schema reference.
func ParseSchemaNameFromFQN(fqn string) string {
	_, schema, _ := SplitSchemaIdentifier(fqn)
	return schema
}

// --- AccountObjectIdentifier ---

// AccountObjectIdentifier identifies an account-level object such as a Database
// or Warehouse.
type AccountObjectIdentifier struct {
	name string
}

// NewAccountObjectIdentifier creates a new AccountObjectIdentifier.
func NewAccountObjectIdentifier(name string) AccountObjectIdentifier {
	return AccountObjectIdentifier{name: name}
}

// Name returns the object name.
func (a AccountObjectIdentifier) Name() string { return a.name }

// FullyQualifiedName returns the quoted identifier.
func (a AccountObjectIdentifier) FullyQualifiedName() string { return quoteIdentifier(a.name) }

// String returns the fully qualified name.
func (a AccountObjectIdentifier) String() string { return a.FullyQualifiedName() }

// Equal reports whether two identifiers refer to the same object.
// Components are quoted when emitted in SQL, so case is significant.
func (a AccountObjectIdentifier) Equal(other AccountObjectIdentifier) bool {
	return a == other
}

// --- DatabaseObjectIdentifier ---

// DatabaseObjectIdentifier identifies a database-level object such as a Schema.
type DatabaseObjectIdentifier struct {
	databaseName string
	name         string
}

// NewDatabaseObjectIdentifier creates a new DatabaseObjectIdentifier.
func NewDatabaseObjectIdentifier(databaseName, name string) DatabaseObjectIdentifier {
	return DatabaseObjectIdentifier{databaseName: databaseName, name: name}
}

// Name returns the object name.
func (d DatabaseObjectIdentifier) Name() string { return d.name }

// DatabaseName returns the parent database name.
func (d DatabaseObjectIdentifier) DatabaseName() string { return d.databaseName }

// FullyQualifiedName returns the quoted "database"."object" identifier.
func (d DatabaseObjectIdentifier) FullyQualifiedName() string {
	return quoteIdentifier(d.databaseName) + "." + quoteIdentifier(d.name)
}

// String returns the fully qualified name.
func (d DatabaseObjectIdentifier) String() string { return d.FullyQualifiedName() }

// Equal reports whether two identifiers refer to the same object.
// Components are quoted when emitted in SQL, so case is significant.
func (d DatabaseObjectIdentifier) Equal(other DatabaseObjectIdentifier) bool {
	return d == other
}

// --- SchemaObjectIdentifier ---

// SchemaObjectIdentifier identifies a schema-level object such as a Table or View.
type SchemaObjectIdentifier struct {
	databaseName string
	schemaName   string
	name         string
}

// NewSchemaObjectIdentifier creates a new SchemaObjectIdentifier.
func NewSchemaObjectIdentifier(databaseName, schemaName, name string) SchemaObjectIdentifier {
	return SchemaObjectIdentifier{databaseName: databaseName, schemaName: schemaName, name: name}
}

// Name returns the object name.
func (s SchemaObjectIdentifier) Name() string { return s.name }

// SchemaName returns the parent schema name.
func (s SchemaObjectIdentifier) SchemaName() string { return s.schemaName }

// DatabaseName returns the parent database name.
func (s SchemaObjectIdentifier) DatabaseName() string { return s.databaseName }

// FullyQualifiedName returns the quoted "database"."schema"."object" identifier.
func (s SchemaObjectIdentifier) FullyQualifiedName() string {
	return quoteIdentifier(s.databaseName) + "." + quoteIdentifier(s.schemaName) + "." + quoteIdentifier(s.name)
}

// String returns the fully qualified name.
func (s SchemaObjectIdentifier) String() string { return s.FullyQualifiedName() }

// Equal reports whether two identifiers refer to the same object.
// Components are quoted when emitted in SQL, so case is significant.
func (s SchemaObjectIdentifier) Equal(other SchemaObjectIdentifier) bool {
	return s == other
}

// --- CallableIdentifier ---

// CallableIdentifier identifies a callable schema-level object (procedure or
// function) that supports overloading. Snowflake identifies these objects by
// name + argument types, so DROP and ALTER commands must include the argument
// type signature.
type CallableIdentifier struct {
	SchemaObjectIdentifier
	argTypes []string
}

// NewCallableIdentifier creates a new CallableIdentifier.
func NewCallableIdentifier(databaseName, schemaName, name string, argTypes []string) CallableIdentifier {
	return CallableIdentifier{
		SchemaObjectIdentifier: NewSchemaObjectIdentifier(databaseName, schemaName, name),
		argTypes:               argTypes,
	}
}

// ArgTypes returns the argument types for the callable.
func (c CallableIdentifier) ArgTypes() []string { return c.argTypes }

// FullyQualifiedName returns the quoted identifier without args (for SHOW queries).
func (c CallableIdentifier) FullyQualifiedName() string {
	return c.SchemaObjectIdentifier.FullyQualifiedName()
}

// FullyQualifiedNameWithArgs returns the identifier with the argument type
// signature appended (e.g. "DB"."SCHEMA"."PROC"(VARCHAR, NUMBER)).
// This form is required for DROP and ALTER statements.
func (c CallableIdentifier) FullyQualifiedNameWithArgs() string {
	return c.SchemaObjectIdentifier.FullyQualifiedName() + "(" + strings.Join(c.argTypes, ", ") + ")"
}

// String returns the fully qualified name with args.
func (c CallableIdentifier) String() string { return c.FullyQualifiedNameWithArgs() }
