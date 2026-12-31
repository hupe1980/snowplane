package snowflake

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/hupe1980/snowplane/api/v1alpha1"
)

// DBTRelease identifies a single release in a platform-owned account. The
// supported subset deliberately excludes quoted names and mutable Git refs.
type DBTRelease struct {
	Connection       string `json:"connection"`
	Account          string `json:"account"`
	Region           string `json:"region"`
	User             string `json:"user"`
	Role             string `json:"role"`
	Warehouse        string `json:"warehouse"`
	Database         string `json:"database"`
	Schema           string `json:"schema"`
	Project          string `json:"project"`
	Repository       string `json:"repository"`
	Origin           string `json:"origin"`
	Commit           string `json:"commit"`
	ProjectDirectory string `json:"projectDirectory"`
	Runtime          string `json:"runtime"`
	Target           string `json:"target"`
}

var (
	releaseName       = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,254}$`)
	releaseConnection = regexp.MustCompile(`^[A-Z0-9_]+-[A-Z0-9_]+$`)

	errReleasePreflight = errors.New("cannot establish approved dbt release context")
)

// Valid restricts all SQL fragments and excludes credentials in Git origins.
func (r DBTRelease) Valid() bool {
	for _, name := range []string{r.Account, r.Region, r.User, r.Role, r.Warehouse, r.Database, r.Schema, r.Project, r.Repository} {
		if !releaseName.MatchString(name) {
			return false
		}
	}
	switch r.Role {
	case "ACCOUNTADMIN", "SECURITYADMIN", "USERADMIN", "SYSADMIN", "ORGADMIN", "GLOBALORGADMIN", "PUBLIC":
		return false
	}
	u, err := url.Parse(r.Origin)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path != "" &&
		!strings.ContainsAny(r.Origin, "?#") && len(r.Connection) <= 255 && releaseConnection.MatchString(r.Connection) &&
		v1alpha1.ValidDBTSource(r.Commit, r.ProjectDirectory, r.Runtime, r.Target)
}

func (r DBTRelease) source(commit string) string {
	path := "@" + r.Database + "." + r.Schema + "." + r.Repository + "/commits/" + commit
	if r.ProjectDirectory != "." {
		path += "/" + r.ProjectDirectory
	}
	return path
}

// DBTReleaseClient is for the protected release job only. The controller
// receives a read-only DBTProjectClient.
type DBTReleaseClient struct {
	session SQLExecutor
	release DBTRelease
}

// NewDBTReleaseClient binds preflight, submission and verification to one session.
func NewDBTReleaseClient(session SQLExecutor, r DBTRelease) *DBTReleaseClient {
	return &DBTReleaseClient{session: session, release: r}
}

// Preflight checks the physical session and repository. For exclusive CREATE,
// absence is enforced by Snowflake itself. Every other path needs live proof.
func (c *DBTReleaseClient) Preflight(ctx context.Context, revision string) error {
	r := c.release
	if !r.Valid() {
		return errReleasePreflight
	}
	var account, region, role, user, warehouse string
	err := c.session.QueryRow(ctx, "SELECT CURRENT_ACCOUNT(), CURRENT_REGION(), CURRENT_ROLE(), CURRENT_USER(), CURRENT_WAREHOUSE()").Scan(&account, &region, &role, &user, &warehouse)
	if err != nil || account != r.Account || region != r.Region || role != r.Role || user != r.User || warehouse != r.Warehouse {
		return errReleasePreflight
	}
	repo, err := NewGitRepositoryClient(c.session).ShowByID(ctx, NewSchemaObjectIdentifier(r.Database, r.Schema, r.Repository))
	if err != nil || repo == nil || repo.Origin != r.Origin {
		return errReleasePreflight
	}
	if revision == "" {
		return nil
	}
	row, err := readDBTProject(ctx, c.session, NewSchemaObjectIdentifier(r.Database, r.Schema, r.Project))
	if err != nil || row.values["owner"] != r.Role {
		return errReleasePreflight
	}
	expected := DBTProjectExpectation{Origin: r.Origin, Commit: revision, Runtime: r.Runtime, Target: r.Target}
	if projectEvidence(row, expected, r.source(revision)).State != "DeploymentObserved" {
		return errReleasePreflight
	}
	return nil
}

// Submit sends one DDL statement after the job has durably recorded intent.
// Even a driver error can mean Snowflake has already applied the change.
func (c *DBTReleaseClient) Submit(ctx context.Context, create bool) error {
	r := c.release
	if !r.Valid() {
		return errReleasePreflight
	}
	name := NewSchemaObjectIdentifier(r.Database, r.Schema, r.Project).FullyQualifiedName()
	source := "'" + r.source(r.Commit) + "'"
	stmt := "ALTER DBT PROJECT " + name + " DEPLOY FROM " + source
	if create {
		stmt = "CREATE DBT PROJECT " + name + " FROM " + source + " DBT_VERSION = '" + r.Runtime + "' DEFAULT_TARGET = '" + r.Target + "' AUTO_COMPILE = FALSE DEFAULT_WRITEBACK = FALSE"
	}
	if _, err := c.session.Exec(ctx, stmt); err != nil {
		return errors.New("dbt deployment outcome unknown")
	}
	return nil
}
