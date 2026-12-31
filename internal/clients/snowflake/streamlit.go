package snowflake

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	v1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake/sqlbuilder"
)

// StreamlitObservation holds the result of observing a Snowflake Streamlit app.
type StreamlitObservation struct {
	// Exists indicates whether the Streamlit was found.
	Exists bool

	// ShowOutput contains the SHOW STREAMLITS row.
	ShowOutput *v1alpha1.StreamlitShowOutput

	// DescribeOutput contains the DESCRIBE STREAMLIT output.
	DescribeOutput *v1alpha1.StreamlitDescribeOutput
}

// CreateStreamlitOptions holds the parameters for creating a Streamlit.
type CreateStreamlitOptions struct {
	Name                       SchemaObjectIdentifier
	From                       *string
	MainFile                   *string
	QueryWarehouse             *string
	Comment                    *string
	Title                      *string
	ExternalAccessIntegrations []string
}

var (
	streamlitIntegration = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,254}$`)
	streamlitStagePath   = regexp.MustCompile(`^@[^/?#~%:][^?#:]*$`)
	streamlitCommit      = regexp.MustCompile(`^[a-fA-F0-9]{40}([a-fA-F0-9]{24})?$`)
)

func validateStreamlitIntegrations(names []string) error {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !streamlitIntegration.MatchString(name) || seen[name] {
			return fmt.Errorf("expected unique simple integration names")
		}
		seen[name] = true
	}
	return nil
}

func validateStreamlitEntry(file *string) error {
	if file != nil && (strings.TrimSpace(*file) == "" || *file == "." || *file == ".." ||
		strings.ContainsAny(*file, "/\\:?#\r\n")) {
		return fmt.Errorf("mainFile must be a filename at the root of the warehouse app")
	}
	return nil
}

// Validate checks a warehouse application without echoing its source.
func (o *CreateStreamlitOptions) Validate() error {
	if !ValidObjectIdentifier(o.Name) {
		return fmt.Errorf("streamlit name is required")
	}
	if o.From != nil && (!streamlitStagePath.MatchString(*o.From) || strings.ContainsAny(*o.From, "\r\n")) {
		return fmt.Errorf("from must reference an internal named stage")
	}
	if err := validateStreamlitIntegrations(o.ExternalAccessIntegrations); err != nil {
		return err
	}
	return validateStreamlitEntry(o.MainFile)
}

// AlterStreamlitOptions holds the parameters for altering a Streamlit.
type AlterStreamlitOptions struct {
	Name SchemaObjectIdentifier

	// MainFile sets the entrypoint file.
	MainFile *string

	// QueryWarehouse sets the query warehouse.
	QueryWarehouse *string

	// Comment sets the comment.
	Comment *string

	// Title sets the display title.
	Title *string

	// ExternalAccessIntegrations sets the integrations list.
	ExternalAccessIntegrations *[]string

	// UnsetFields lists Snowflake parameter names to UNSET.
	UnsetFields []string
}

// Validate checks the AlterStreamlitOptions for validity.
func (o *AlterStreamlitOptions) Validate() error {
	if !ValidObjectIdentifier(o.Name) {
		return fmt.Errorf("streamlit name is required")
	}

	if o.ExternalAccessIntegrations != nil {
		if len(*o.ExternalAccessIntegrations) == 0 {
			return fmt.Errorf("use UNSET to remove integrations")
		}
		if err := validateStreamlitIntegrations(*o.ExternalAccessIntegrations); err != nil {
			return err
		}
	}
	return validateStreamlitEntry(o.MainFile)
}

// HasChanges reports whether any fields are set for alteration.
func (o *AlterStreamlitOptions) HasChanges() bool {
	return o.MainFile != nil || o.QueryWarehouse != nil || o.Comment != nil ||
		o.Title != nil || o.ExternalAccessIntegrations != nil ||
		len(o.UnsetFields) > 0
}

// buildCreateStreamlitSQL builds the CREATE STREAMLIT SQL.
func buildCreateStreamlitSQL(opts CreateStreamlitOptions) (string, error) {
	var b sqlbuilder.Builder

	b.WriteString("CREATE STREAMLIT ")
	b.WriteString(opts.Name.FullyQualifiedName())

	if opts.From != nil {
		b.WriteString(" FROM '")
		b.WriteString(sqlbuilder.EscapeString(*opts.From))
		b.WriteString("'")
	}

	if opts.MainFile != nil {
		b.WriteString(" MAIN_FILE = '")
		b.WriteString(sqlbuilder.EscapeString(*opts.MainFile))
		b.WriteString("'")
	}

	if opts.QueryWarehouse != nil {
		b.WriteString(" QUERY_WAREHOUSE = ")
		b.WriteString(sqlbuilder.QuoteIdentifier(*opts.QueryWarehouse))
	}

	b.SetString("COMMENT", opts.Comment)

	if opts.Title != nil {
		b.WriteString(" TITLE = '")
		b.WriteString(sqlbuilder.EscapeString(*opts.Title))
		b.WriteString("'")
	}

	if len(opts.ExternalAccessIntegrations) > 0 {
		b.WriteString(" EXTERNAL_ACCESS_INTEGRATIONS = (")

		for i, name := range opts.ExternalAccessIntegrations {
			if i > 0 {
				b.WriteString(", ")
			}

			b.WriteString(sqlbuilder.QuoteIdentifier(name))
		}

		b.WriteString(")")
	}

	if err := b.Err(); err != nil {
		return "", err
	}

	return b.String(), nil
}

// buildAlterStreamlitStatements builds the ALTER STREAMLIT SQL statements.
func buildAlterStreamlitStatements(opts AlterStreamlitOptions) ([]string, error) {
	fqn := opts.Name.FullyQualifiedName()

	var stmts []string

	// Build a single SET statement with all SET fields.
	var setParts []string

	if opts.MainFile != nil {
		setParts = append(setParts, fmt.Sprintf("MAIN_FILE = '%s'", sqlbuilder.EscapeString(*opts.MainFile)))
	}

	if opts.QueryWarehouse != nil {
		setParts = append(setParts, fmt.Sprintf("QUERY_WAREHOUSE = %s", sqlbuilder.QuoteIdentifier(*opts.QueryWarehouse)))
	}

	if opts.Comment != nil {
		setParts = append(setParts, fmt.Sprintf("COMMENT = '%s'", sqlbuilder.EscapeString(*opts.Comment)))
	}

	if opts.Title != nil {
		setParts = append(setParts, fmt.Sprintf("TITLE = '%s'", sqlbuilder.EscapeString(*opts.Title)))
	}

	if opts.ExternalAccessIntegrations != nil {
		names := make([]string, len(*opts.ExternalAccessIntegrations))
		for i, n := range *opts.ExternalAccessIntegrations {
			names[i] = sqlbuilder.QuoteIdentifier(n)
		}

		setParts = append(setParts, fmt.Sprintf("EXTERNAL_ACCESS_INTEGRATIONS = (%s)", strings.Join(names, ", ")))
	}

	if len(setParts) > 0 {
		stmt := fmt.Sprintf("ALTER STREAMLIT %s SET %s", fqn, strings.Join(setParts, " "))
		stmts = append(stmts, stmt)
	}

	// Only these resettable properties are managed by this adapter.
	for _, field := range opts.UnsetFields {
		var conflict bool
		switch field {
		case "COMMENT":
			conflict = opts.Comment != nil
		case "TITLE":
			conflict = opts.Title != nil
		case "EXTERNAL_ACCESS_INTEGRATIONS":
			conflict = opts.ExternalAccessIntegrations != nil
		default:
			return nil, fmt.Errorf("unsupported Streamlit property reset")
		}
		if conflict {
			return nil, fmt.Errorf("cannot set and unset the same Streamlit property")
		}
	}
	if len(opts.UnsetFields) > 0 {
		stmts = append(stmts, "ALTER STREAMLIT "+fqn+" UNSET "+strings.Join(opts.UnsetFields, ", "))
	}

	return stmts, nil
}

// StreamlitClient provides operations against Snowflake Streamlits.
type StreamlitClient struct {
	client SQLExecutor
}

// NewStreamlitClient creates a new StreamlitClient.
func NewStreamlitClient(c SQLExecutor) *StreamlitClient {
	return &StreamlitClient{client: c}
}

// Create creates a Streamlit in Snowflake.
func (c *StreamlitClient) Create(ctx context.Context, opts CreateStreamlitOptions) error {
	if err := opts.Validate(); err != nil {
		return NewTerminalError(fmt.Errorf("invalid create streamlit options: %w", err))
	}

	sql, err := buildCreateStreamlitSQL(opts)
	if err != nil {
		return NewTerminalError(fmt.Errorf("building create streamlit SQL: %w", err))
	}

	if _, err := c.client.Exec(ctx, sql); err != nil {
		return fmt.Errorf("creating streamlit %s: %w", opts.Name, err)
	}

	return nil
}

// Alter alters a Streamlit in Snowflake.
func (c *StreamlitClient) Alter(ctx context.Context, opts AlterStreamlitOptions) error {
	if err := opts.Validate(); err != nil {
		return NewTerminalError(fmt.Errorf("invalid alter streamlit options: %w", err))
	}

	stmts, err := buildAlterStreamlitStatements(opts)
	if err != nil {
		return NewTerminalError(fmt.Errorf("building alter streamlit statements: %w", err))
	}

	for _, stmt := range stmts {
		if _, err := c.client.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("altering streamlit %s: %w", opts.Name, err)
		}
	}

	return nil
}

// Drop drops a Streamlit from Snowflake.
func (c *StreamlitClient) Drop(ctx context.Context, name SchemaObjectIdentifier) error {
	if !ValidObjectIdentifier(name) {
		return NewTerminalError(fmt.Errorf("streamlit name is required"))
	}

	stmt := sqlbuilder.DropIfExists("STREAMLIT", name.FullyQualifiedName())

	if _, err := c.client.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("dropping streamlit %s: %w", name, err)
	}

	return nil
}

// buildShowStreamlitByIDSQL builds a SHOW STREAMLITS LIKE SQL.
func buildShowStreamlitByIDSQL(name SchemaObjectIdentifier) string {
	scope := fmt.Sprintf("SCHEMA %s.%s",
		sqlbuilder.QuoteIdentifier(name.DatabaseName()),
		sqlbuilder.QuoteIdentifier(name.SchemaName()))
	return sqlbuilder.ShowLikeIn("STREAMLITS", name.Name(), scope)
}

// buildDescribeStreamlitSQL builds the DESCRIBE STREAMLIT SQL.
func buildDescribeStreamlitSQL(name SchemaObjectIdentifier) string {
	return fmt.Sprintf("DESCRIBE STREAMLIT %s", name.FullyQualifiedName())
}

// ShowByID queries SHOW STREAMLITS for a specific Streamlit within a schema.
func (c *StreamlitClient) ShowByID(ctx context.Context, name SchemaObjectIdentifier) (*v1alpha1.StreamlitShowOutput, error) {
	if !ValidObjectIdentifier(name) {
		return nil, NewTerminalError(fmt.Errorf("streamlit name is required"))
	}

	rows, err := c.client.Query(ctx, buildShowStreamlitByIDSQL(name))
	if err != nil {
		return nil, fmt.Errorf("showing streamlit %s: %w", name, err)
	}
	defer closeRows(rows)

	return scanStreamlitShowOutput(rows, name)
}

// Describe queries DESCRIBE STREAMLIT.
func (c *StreamlitClient) Describe(ctx context.Context, name SchemaObjectIdentifier) (*v1alpha1.StreamlitDescribeOutput, error) {
	if !ValidObjectIdentifier(name) {
		return nil, NewTerminalError(fmt.Errorf("streamlit name is required"))
	}

	rows, err := c.client.Query(ctx, buildDescribeStreamlitSQL(name))
	if err != nil {
		return nil, fmt.Errorf("describing streamlit %s: %w", name, err)
	}
	defer closeRows(rows)

	return scanStreamlitDescribeOutput(rows)
}

// Observe combines ShowByID and Describe into a StreamlitObservation.
func (c *StreamlitClient) Observe(ctx context.Context, name SchemaObjectIdentifier) (*StreamlitObservation, error) {
	show, err := c.ShowByID(ctx, name)
	if err != nil {
		if IsObjectNotFound(err) {
			return &StreamlitObservation{Exists: false}, nil
		}

		return nil, err
	}

	obs := &StreamlitObservation{
		Exists:     true,
		ShowOutput: show,
	}

	desc, err := c.Describe(ctx, name)
	if err != nil {
		// The role may see the object without access to its metadata.
		// Preserve SHOW data and let the adapter clear any previous evidence.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return obs, nil
	}
	if desc.Name != name.Name() {
		return nil, fmt.Errorf("%w: unexpected Streamlit identity", ErrInconclusiveObservation)
	}
	obs.DescribeOutput = desc

	return obs, nil
}

// scanStreamlitShowOutput scans SHOW STREAMLITS results for a matching row.
func scanStreamlitShowOutput(rows *sql.Rows, name SchemaObjectIdentifier) (*v1alpha1.StreamlitShowOutput, error) {
	return scanScopedShowOutput(rows, name, func(m map[string]string) (*v1alpha1.StreamlitShowOutput, error) {
		return &v1alpha1.StreamlitShowOutput{
			CreatedOn:      m["created_on"],
			Name:           m["name"],
			DatabaseName:   m["database_name"],
			SchemaName:     m["schema_name"],
			Title:          m["title"],
			Comment:        m["comment"],
			Owner:          m["owner"],
			QueryWarehouse: m["query_warehouse"],
			OwnerRoleType:  m["owner_role_type"],
		}, nil
	})
}

// scanStreamlitDescribeOutput projects an allowlist of public metadata.
// An absent, NULL or empty location has no documented absence guarantee.
// The last Git revision is historical. Live files are independently writable.
func scanStreamlitDescribeOutput(rows *sql.Rows) (*v1alpha1.StreamlitDescribeOutput, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("reading Streamlit metadata: %w", err)
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: missing Streamlit metadata", ErrInconclusiveObservation)
	}
	values := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("%w: unreadable Streamlit metadata", ErrInconclusiveObservation)
	}
	if rows.Next() || rows.Err() != nil || rows.NextResultSet() {
		return nil, fmt.Errorf("%w: expected one complete Streamlit description", ErrInconclusiveObservation)
	}

	result := &v1alpha1.StreamlitDescribeOutput{
		VersionState: v1alpha1.StreamlitVersionUnknown,
		Runtime:      v1alpha1.StreamlitRuntimeUnknown,
	}
	legacy := false
	var integrations, secrets string
	seen := make(map[string]bool, len(cols))
	for i, col := range cols {
		key := strings.ToLower(col)
		if seen[key] {
			return nil, fmt.Errorf("%w: duplicate Streamlit metadata column", ErrInconclusiveObservation)
		}
		seen[key] = true
		v := values[i].String
		switch key {
		case "title":
			result.Title = v
		case "main_file":
			if !strings.Contains(v, "://") {
				result.MainFile = v
			}
		case "query_warehouse":
			result.QueryWarehouse = v
		case "name":
			result.Name = v
		case "comment":
			result.Comment = v
		case "external_access_integrations":
			integrations = strings.TrimSpace(v)
		case "external_access_secrets":
			secrets = strings.TrimSpace(v)
		case "root_location":
			legacy = strings.TrimSpace(v) != "" && !strings.EqualFold(strings.TrimSpace(v), "NULL")
		case "runtime_name":
			switch {
			case v == "SYSTEM$WAREHOUSE_RUNTIME":
				result.Runtime = v1alpha1.StreamlitRuntimeWarehouse
			case strings.HasPrefix(v, "SYSTEM$ST_CONTAINER_RUNTIME_"):
				result.Runtime = v1alpha1.StreamlitRuntimeContainer
			}
		case "last_version_git_commit_hash":
			if streamlitCommit.MatchString(v) {
				result.LastVersionGitCommitHash = v
			}
		case "live_version_location_uri":
			if location := strings.TrimSpace(v); location != "" && !strings.EqualFold(location, "NULL") {
				result.VersionState = v1alpha1.StreamlitLivePresent
			}
		}
	}
	result.ExternalAccessState, result.ExternalAccessIntegrations = streamlitAccess(integrations, secrets)
	if legacy {
		result.Runtime = v1alpha1.StreamlitRuntimeLegacyRoot
		result.VersionState = v1alpha1.StreamlitVersionUnknown
		result.LastVersionGitCommitHash = ""
	}
	return result, nil
}

// streamlitAccess accepts explicit empty collections as evidence of absence.
// SQL NULL, unsupported identifiers and missing columns must never authorize cleanup.
func streamlitAccess(integrations, secrets string) (v1alpha1.StreamlitAccessState, []string) {
	if secrets == "" || (secrets[0] != '[' && secrets[0] != '{') || !json.Valid([]byte(secrets)) {
		return v1alpha1.StreamlitAccessUnknown, nil
	}
	if strings.TrimSpace(secrets[1:len(secrets)-1]) != "" {
		return v1alpha1.StreamlitAccessSecrets, nil
	}

	var names []string
	if strings.HasPrefix(integrations, "[") {
		if json.Unmarshal([]byte(integrations), &names) != nil {
			return v1alpha1.StreamlitAccessUnknown, nil
		}
	} else {
		// Some drivers return a comma-separated identifier list.
		if integrations == "" || strings.EqualFold(integrations, "NULL") {
			return v1alpha1.StreamlitAccessUnknown, nil
		}
		names = strings.Split(integrations, ",")
		for i := range names {
			names[i] = strings.TrimSpace(names[i])
		}
	}
	if len(names) == 0 {
		return v1alpha1.StreamlitAccessNone, nil
	}
	if validateStreamlitIntegrations(names) != nil {
		return v1alpha1.StreamlitAccessUnknown, nil
	}
	slices.Sort(names)
	return v1alpha1.StreamlitAccessIntegrations, names
}
