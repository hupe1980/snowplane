//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// Exercise the published manifests and filter. The independent job supplies
// a projection of its effective settings, never a profiles.yml or credentials.
func TestDBTReview(t *testing.T) {
	read := func(file string, to any) {
		b, err := os.ReadFile("../../" + file)
		require.NoError(t, err)
		require.NoError(t, yaml.UnmarshalStrict(b, to))
	}
	var app api.DBTProject
	var repo api.GitRepository
	read("config/samples/dbtproject_basic.yaml", &app)
	read("config/samples/gitrepository_basic.yaml", &repo)
	pc := api.ProviderConfig{}
	pc.Kind = "ProviderConfig"
	pc.APIVersion = app.APIVersion
	pc.Namespace, pc.Name = app.Namespace, app.Spec.ProviderRef.Name
	pc.UID, pc.Generation = "reviewed-provider-uid", 3
	pc.Status.ObservedGeneration = pc.Generation
	pc.Status.CredentialVersion = "verified-revision"
	pc.Status.Identity = &api.ProviderIdentity{Account: "TEST123", Region: "AWS_EU_CENTRAL_1"}
	conditions.SetReady(&pc, "verified")
	app.UID, app.Generation = "reviewed-project-uid", 2
	repo.UID, repo.Generation = "reviewed-repository-uid", 1
	source := func(uid string) *api.ObservationSource {
		return &api.ObservationSource{ProviderIdentity: *pc.Status.Identity, ResourceUID: uid, ProviderUID: string(pc.UID), ProviderGeneration: pc.Generation, CredentialVersion: pc.Status.CredentialVersion}
	}
	repo.Status.ObservedGeneration = repo.Generation
	repo.Status.Source = source(string(repo.UID))
	repo.Status.ShowOutput = &api.GitRepositoryShowOutput{Name: repo.Spec.Name, DatabaseName: *repo.Spec.DatabaseName, SchemaName: *repo.Spec.SchemaName, Origin: repo.Spec.Origin}
	conditions.SetReady(&repo, "verified")
	app.Status.ObservedGeneration = app.Generation
	app.Status.Source = source(string(app.UID))
	app.Status.FullyQualifiedName = `"MY_DATABASE"."MY_SCHEMA"."ORDERS"`
	app.Status.DeploymentState, app.Status.ObservedCommit = "RevisionMismatch", strings.Repeat("a", 40)
	conditions.SetReady(&app, "verified")
	plan := map[string]any{
		"account": "TEST123", "region": "AWS_EU_CENTRAL_1", "database": "MY_DATABASE", "schema": "MY_SCHEMA", "project": "ORDERS",
		"repositoryUID": string(repo.UID), "commit": app.Spec.Commit, "projectDirectory": "orders", "profile": "orders_analytics",
		"runtime": "1.12.3", "target": "test", "role": "ORDERS_RUNNER", "warehouse": "TEST_WH", "autoCompile": false,
		"defaultWriteback": false, "externalAccessIntegrations": []string{},
	}
	input := func() string {
		var b bytes.Buffer
		w := json.NewEncoder(&b)
		for _, v := range []any{app, repo, pc, map[string]any{"executionFrozen": true, "request": plan}} {
			require.NoError(t, w.Encode(v))
		}
		return b.String()
	}
	reviewFile := "../../hack/dbt-approval.example.json"
	check := func(data string, pass bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "jq", "-cse", "--slurpfile", "approved", reviewFile, "-f", "../../hack/check-dbt-review.jq")
		cmd.Stdin = strings.NewReader(data)
		out, err := cmd.CombinedOutput()
		if pass {
			require.NoError(t, err, string(out))
			require.Equal(t, `["dbt-review","orders-test-001","reviewed-project-uid",2,"reviewed-provider-uid","verified-revision"]`, strings.TrimSpace(string(out)))
		} else {
			require.Error(t, err)
			require.Empty(t, out)
		}
	}
	check(input(), true)
	for key, value := range map[string]any{
		"role": "OTHER", "profile": "secret-canary", "account": "PROD", "target": "prod", "projectDirectory": "orders/../prod",
		"runtime": "1.8.0", "commit": "main", "warehouse": "OTHER", "database": "OTHER", "schema": "OTHER",
		"autoCompile": true, "externalAccessIntegrations": []string{"network"}, "defaultWriteback": true,
	} {
		original := plan[key]
		plan[key] = value
		check(input(), false)
		plan[key] = original
	}
	original := input()
	for _, tc := range [][2]string{
		{`"executionFrozen":true`, `"executionFrozen":false`},
		{`"RevisionMismatch"`, `"SettingsMismatch"`},
		{`"credentialVersion":"verified-revision"`, `"credentialVersion":"rotated"`},
		{`"uid":"reviewed-provider-uid"`, `"uid":"production"`},
		{`"uid":"reviewed-repository-uid"`, `"uid":"replacement"`},
		{`"role":"ORDERS_RUNNER"`, `"role":"ORDERS_RUNNER","token":"secret-canary"`},
		{`"providerRef":{"name":"default"}`, `"providerRef":{"name":"production"}`},
		{`"observeOnly":true`, `"observeOnly":false`},
	} {
		modified := strings.Replace(original, tc[0], tc[1], 1)
		require.NotEqual(t, original, modified)
		check(modified, false)
	}
	check(original+"{}\n", false)
	check(strings.Replace(original, `"executionFrozen":true`, `"executionFrozen":true,"extra":1`, 1), false)
	app.Status.DeploymentState = "DeploymentObserved"
	check(input(), false)
	app.Status.ObservedCommit = app.Spec.Commit
	check(input(), true)
	pc.Status.Identity.Account = "PRODUCTION"
	check(input(), false)
	pc.Status.Identity.Account = "TEST123"

	// A matching approval cannot override the deployment safety limits.
	var approval map[string]any
	read("hack/dbt-approval.example.json", &approval)
	reviewFile = filepath.Join(t.TempDir(), "approval.json")
	approval["request"] = plan
	for key, value := range map[string]any{
		"autoCompile": true, "defaultWriteback": true, "externalAccessIntegrations": []string{"network"},
		"profile": "test\nunsafe",
	} {
		originalValue := plan[key]
		plan[key] = value
		body, err := json.Marshal(approval)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(reviewFile, body, 0o600))
		check(input(), false)
		plan[key] = originalValue
	}
}
