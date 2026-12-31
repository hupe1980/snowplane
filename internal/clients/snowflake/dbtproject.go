package snowflake

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"

	kjson "sigs.k8s.io/json"
)

// DBTProjectExpectation contains account-local comparison inputs. The Git
// origin and execution target must never be copied into status or logs.
type DBTProjectExpectation struct {
	Origin, Runtime, Target, Commit string
}

// DBTProjectObservation is the complete public projection of a DESCRIBE row.
// A deployment record establishes neither build success nor live file integrity.
type DBTProjectObservation struct {
	State, Commit string
}

type dbtReader interface {
	Query(context.Context, string, ...any) (*sql.Rows, error)
}

// DBTProjectClient has no write or execution primitive.
type DBTProjectClient struct{ reader dbtReader }

// NewDBTProjectClient constructs a read-only project inspector.
func NewDBTProjectClient(reader dbtReader) *DBTProjectClient {
	return &DBTProjectClient{reader: reader}
}

var (
	errDBTObservation = errors.New("cannot establish dbt project metadata from DESCRIBE")
	gitCommitRE       = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Observe reads one exactly named object. Raw driver errors and result cells
// can disclose locations, profiles and users. Keep them inside this boundary.
func (c *DBTProjectClient) Observe(ctx context.Context, id SchemaObjectIdentifier, expected DBTProjectExpectation) (*DBTProjectObservation, error) {
	row, err := readDBTProject(ctx, c.reader, id)
	if err != nil {
		return nil, err
	}
	return projectEvidence(row, expected, ""), nil
}

type dbtProjectRow struct {
	values          map[string]string
	reportsSettings bool
}

func readDBTProject(ctx context.Context, reader dbtReader, id SchemaObjectIdentifier) (*dbtProjectRow, error) {
	if !ValidObjectIdentifier(id) {
		return nil, errDBTObservation
	}
	rows, err := reader.Query(ctx, "DESCRIBE DBT PROJECT "+id.FullyQualifiedName())
	if err != nil {
		if errors.Is(err, ErrInsufficientPrivileges) || errors.Is(err, ErrSQLCompilation) || IsTerminalError(err) {
			return nil, NewTerminalError(errDBTObservation)
		}
		return nil, errDBTObservation
	}
	defer func() { _ = rows.Close() }()
	// A NULL setting and a missing column have different meanings. The
	// scanner omits NULLs, so check the schema before consuming the row.
	columns, err := rows.Columns()
	if err != nil {
		return nil, errDBTObservation
	}
	// DESCRIBE is scoped by its fully qualified argument. Its result has a
	// project name but no database_name or schema_name columns.
	row, err := scanShowRow(rows, NewAccountObjectIdentifier(id.Name()), nil)
	if err != nil {
		return nil, errDBTObservation
	}
	return &dbtProjectRow{
		values:          row,
		reportsSettings: slices.Contains(columns, "external_access_integrations") && slices.Contains(columns, "default_environment"),
	}, nil
}

func projectEvidence(result *dbtProjectRow, expected DBTProjectExpectation, verifiedStage string) *DBTProjectObservation {
	row := result.values
	obs := &DBTProjectObservation{State: "ProvenanceUnavailable"}
	if row["default_version"] == "" {
		return obs
	}
	if row["default_version"] != "LIVE" {
		obs.State = "LegacyVersionModel"
		return obs
	}
	var from struct {
		Commit string `json:"git_commit"`
		URL    string `json:"git_url"`
		Stage  string `json:"stage_url"`
	}
	issues, err := kjson.UnmarshalStrict([]byte(row["last_deployed_from"]), &from, kjson.DisallowDuplicateFields)
	if err != nil || len(issues) > 0 || !gitCommitRE.MatchString(from.Commit) {
		return obs
	}
	obs.Commit = from.Commit
	// Only a caller that independently verified the repository origin and
	// full immutable stage path can use stage-only evidence.
	if (from.URL == "") == (from.Stage == "") || expected.Origin == "" || (from.Stage != "" && verifiedStage == "") {
		return obs
	}
	_, hasEnvironment := row["default_environment"]
	switch {
	case from.URL != "" && from.URL != expected.Origin || from.Stage != "" && from.Stage != verifiedStage:
		obs.State = "SourceMismatch"
	case !result.reportsSettings || row["dbt_version"] == "" || row["default_target"] == "" || row["default_writeback"] == "" || row["auto_compile"] == "":
		return obs
	case hasEnvironment || row["dbt_version"] != expected.Runtime || row["default_target"] != expected.Target ||
		!strings.EqualFold(row["default_writeback"], "false") || !strings.EqualFold(row["auto_compile"], "false") ||
		row["external_access_integrations"] != "" && row["external_access_integrations"] != "[]":
		obs.State = "SettingsMismatch"
	case from.Commit != expected.Commit:
		// A pending revision is reviewable only after all settings match.
		obs.State = "RevisionMismatch"
	default:
		obs.State = "DeploymentObserved"
	}
	return obs
}
