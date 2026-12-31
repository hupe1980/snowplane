package snowflake

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	v1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake/sqlbuilder"
)

// ViewObservation holds the result of observing a Snowflake view.
type ViewObservation struct {
	// Exists indicates whether the view was found.
	Exists bool

	// ShowOutput contains the SHOW VIEWS row.
	ShowOutput *v1alpha1.ViewShowOutput
}

// CreateViewOptions holds the parameters for creating a view.
type CreateViewOptions struct {
	Name           SchemaObjectIdentifier
	Statement      string
	Secure         bool
	Comment        *string
	ChangeTracking *bool

	// UseCreateOrAlter emits CREATE OR ALTER VIEW instead of
	// CREATE VIEW for an existing managed view.
	UseCreateOrAlter bool
}

// Validate checks the CreateViewOptions for validity.
func (o *CreateViewOptions) Validate() error {
	var errs []error

	if !ValidObjectIdentifier(o.Name) {
		errs = append(errs, fmt.Errorf("view name is required"))
	}

	if o.Statement == "" {
		errs = append(errs, fmt.Errorf("view statement (AS query) is required"))
	}

	return errors.Join(errs...)
}

// AlterViewOptions holds the parameters for altering a view.
type AlterViewOptions struct {
	Name           SchemaObjectIdentifier
	Secure         *bool
	Comment        *string
	ChangeTracking *bool

	// ReplaceStatement, when non-nil, indicates the view body (AS query) has
	// changed. Since ALTER VIEW cannot change the statement, the Alter method
	// issues CREATE OR ALTER VIEW instead. All other mutable fields
	// (Secure, Comment, ChangeTracking) are applied in the same operation.
	ReplaceStatement *ReplaceViewStatement

	// UnsetFields lists Snowflake parameter names to revert to server defaults.
	UnsetFields []string
}

// ReplaceViewStatement carries the full view spec needed for a
// CREATE OR ALTER VIEW when the statement changes.
type ReplaceViewStatement struct {
	Statement      string
	Secure         bool
	Comment        *string
	ChangeTracking *bool
}

// Validate checks the AlterViewOptions for validity.
func (o *AlterViewOptions) Validate() error {
	if !ValidObjectIdentifier(o.Name) {
		return fmt.Errorf("view name is required")
	}

	return nil
}

// HasChanges reports whether any fields are set for alteration.
func (o *AlterViewOptions) HasChanges() bool {
	return o.ReplaceStatement != nil ||
		o.Secure != nil ||
		o.Comment != nil ||
		o.ChangeTracking != nil ||
		len(o.UnsetFields) > 0
}

// ViewClient provides operations against Snowflake views.
type ViewClient struct {
	client SQLExecutor
}

// NewViewClient creates a new ViewClient backed by the given SQLExecutor.
func NewViewClient(c SQLExecutor) *ViewClient {
	return &ViewClient{client: c}
}

// buildCreateViewSQL builds the CREATE VIEW SQL statement.
func buildCreateViewSQL(opts CreateViewOptions) (string, error) {
	var b sqlbuilder.Builder

	if opts.UseCreateOrAlter {
		b.WriteString("CREATE OR ALTER")
	} else {
		b.WriteString("CREATE")
	}

	if opts.Secure {
		b.WriteString(" SECURE")
	}

	b.WriteString(" VIEW")

	b.WriteString(" ")
	b.WriteString(opts.Name.FullyQualifiedName())

	b.SetBool("CHANGE_TRACKING", opts.ChangeTracking)
	b.SetString("COMMENT", opts.Comment)

	b.WriteString(" AS ")
	b.WriteString(opts.Statement)

	if err := b.Err(); err != nil {
		return "", err
	}

	return b.String(), nil
}

// Create creates a view in Snowflake.
func (v *ViewClient) Create(ctx context.Context, opts CreateViewOptions) error {
	if err := opts.Validate(); err != nil {
		return NewTerminalError(fmt.Errorf("invalid create view options: %w", err))
	}

	sql, err := buildCreateViewSQL(opts)
	if err != nil {
		return NewTerminalError(fmt.Errorf("building create view SQL: %w", err))
	}

	if _, err := v.client.Exec(ctx, sql); err != nil {
		return fmt.Errorf("creating view %s: %w", opts.Name, err)
	}

	return nil
}

// buildAlterViewStatements builds the ALTER VIEW SQL statements.
func buildAlterViewStatements(opts AlterViewOptions) ([]string, error) {
	var statements []string

	fqn := opts.Name.FullyQualifiedName()

	// Handle SECURE as a separate SET/UNSET.
	if opts.Secure != nil {
		if *opts.Secure {
			statements = append(statements, fmt.Sprintf("ALTER VIEW %s SET SECURE", fqn))
		} else {
			statements = append(statements, fmt.Sprintf("ALTER VIEW %s UNSET SECURE", fqn))
		}
	}

	// Build SET clause for other parameters.
	var sc sqlbuilder.SetClauses

	sc.String("COMMENT", opts.Comment)
	sc.Bool("CHANGE_TRACKING", opts.ChangeTracking)

	alterStmts, err := sqlbuilder.BuildAlterStatements("VIEW", fqn, &sc, opts.UnsetFields)
	if err != nil {
		return nil, err
	}

	statements = append(statements, alterStmts...)

	return statements, nil
}

// Alter alters a view in Snowflake. Only changed fields are sent.
// A definition update must not silently replace the view on failure.
func (v *ViewClient) Alter(ctx context.Context, opts AlterViewOptions) error {
	if err := opts.Validate(); err != nil {
		return NewTerminalError(fmt.Errorf("invalid alter view options: %w", err))
	}

	if rs := opts.ReplaceStatement; rs != nil {
		return v.Create(ctx, CreateViewOptions{
			Name:             opts.Name,
			Statement:        rs.Statement,
			Secure:           rs.Secure,
			Comment:          rs.Comment,
			ChangeTracking:   rs.ChangeTracking,
			UseCreateOrAlter: true,
		})
	}

	stmts, err := buildAlterViewStatements(opts)
	if err != nil {
		return NewTerminalError(fmt.Errorf("building alter view statements: %w", err))
	}

	for _, stmt := range stmts {
		if _, err := v.client.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("altering view %s: %w", opts.Name, err)
		}
	}

	return nil
}

// buildDropViewSQL builds the DROP VIEW SQL statement.
func buildDropViewSQL(name SchemaObjectIdentifier) string {
	return sqlbuilder.DropIfExists("VIEW", name.FullyQualifiedName())
}

// Drop drops a view from Snowflake.
func (v *ViewClient) Drop(ctx context.Context, name SchemaObjectIdentifier) error {
	if !ValidObjectIdentifier(name) {
		return NewTerminalError(fmt.Errorf("view name is required"))
	}

	if _, err := v.client.Exec(ctx, buildDropViewSQL(name)); err != nil {
		return fmt.Errorf("dropping view %s: %w", name, err)
	}

	return nil
}

// buildShowViewByIDSQL builds a SHOW VIEWS LIKE SQL statement scoped to a schema.
func buildShowViewByIDSQL(name SchemaObjectIdentifier) string {
	scope := fmt.Sprintf("SCHEMA %s.%s",
		sqlbuilder.QuoteIdentifier(name.DatabaseName()),
		sqlbuilder.QuoteIdentifier(name.SchemaName()))
	return sqlbuilder.ShowLikeIn("VIEWS", name.Name(), scope)
}

// ShowByID queries SHOW VIEWS for a specific view name within a schema.
func (v *ViewClient) ShowByID(ctx context.Context, name SchemaObjectIdentifier) (*v1alpha1.ViewShowOutput, error) {
	if !ValidObjectIdentifier(name) {
		return nil, NewTerminalError(fmt.Errorf("view name is required"))
	}

	rows, err := v.client.Query(ctx, buildShowViewByIDSQL(name))
	if err != nil {
		return nil, fmt.Errorf("showing view %s: %w", name, err)
	}
	defer closeRows(rows)

	return scanViewShowOutput(rows, name)
}

// Observe combines ShowByID into a ViewObservation.
func (v *ViewClient) Observe(ctx context.Context, name SchemaObjectIdentifier) (*ViewObservation, error) {
	show, err := v.ShowByID(ctx, name)
	if err != nil {
		if IsObjectNotFound(err) {
			return &ViewObservation{Exists: false}, nil
		}

		return nil, err
	}

	return &ViewObservation{
		Exists:     true,
		ShowOutput: show,
	}, nil
}

// scanViewShowOutput scans SHOW VIEWS results for a matching row.
func scanViewShowOutput(rows *sql.Rows, name SchemaObjectIdentifier) (*v1alpha1.ViewShowOutput, error) {
	return scanScopedShowOutput(rows, name, func(m map[string]string) (*v1alpha1.ViewShowOutput, error) {
		return &v1alpha1.ViewShowOutput{
			CreatedOn:      m["created_on"],
			Name:           m["name"],
			DatabaseName:   m["database_name"],
			SchemaName:     m["schema_name"],
			Comment:        m["comment"],
			Owner:          m["owner"],
			IsSecure:       strings.EqualFold(m["is_secure"], "true"),
			Text:           m["text"],
			ChangeTracking: strings.EqualFold(m["change_tracking"], "ON"),
		}, nil
	})
}
