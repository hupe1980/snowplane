//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/utils/conditions"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/provider"
)

// Exercise the actual policy in the API server. No grants, live versions or
// production connections are needed to reject an out-of-scope request.
func TestStreamlitPreviewAdmission(t *testing.T) {
	ensureTestNamespace(t, "preview")
	installAdmissionExample(t, "streamlit-preview")
	pc, app := previewManifests(t)
	check := func(o client.Object) error {
		return k8sClient.Create(ctx, o, client.DryRunAll, client.FieldValidation(metav1.FieldValidationStrict))
	}
	require.NoError(t, check(&pc))
	require.NoError(t, pc.Spec.Validate())
	require.Equal(t, pc.Namespace, app.Namespace)
	require.Equal(t, pc.Name, app.Spec.ProviderRef.Name)
	require.Equal(t, []string{"SANDBOX.APPS"}, pc.Spec.AllowedSchemas)
	require.Equal(t, "PREVIEW_INSPECTOR", pc.Spec.Role)
	scope := &provider.ResolvedProvider{
		AllowedDatabases: pc.Spec.AllowedDatabases,
		AllowedSchemas:   pc.Spec.AllowedSchemas,
	}
	require.True(t, provider.IsDatabaseAllowed(scope, "SANDBOX"))
	require.True(t, provider.IsSchemaAllowed(scope, "SANDBOX", "APPS"))
	require.False(t, provider.IsDatabaseAllowed(scope, "PROD"))
	require.False(t, provider.IsSchemaAllowed(scope, "SANDBOX", `"PROD"."APPS"`))
	require.False(t, provider.IsSchemaAllowed(scope, "SANDBOX", "PRIVATE"))

	blocked := app.DeepCopy()
	blocked.Spec.DatabaseName = new("PROD")
	require.Eventually(t, func() bool {
		err := check(blocked.DeepCopy())
		return err != nil && strings.Contains(err.Error(), "streamlit-preview.snowplane")
	}, defaultTimeout, defaultInterval)
	require.NoError(t, check(app.DeepCopy()))
	// A paused record also lets us check UPDATE with no active provider.
	saved := app.DeepCopy()
	saved.Spec.Paused = true
	require.NoError(t, k8sClient.Create(ctx, saved))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, saved)) })
	changed := saved.DeepCopy()
	changed.Spec.WarehouseName = new("PROD_WH")
	// Patch only the warehouse so a concurrent paused status update cannot mask the denial.
	require.ErrorContains(t, k8sClient.Patch(ctx, changed, client.MergeFrom(saved), client.DryRunAll), "streamlit-preview.snowplane")
	for name, change := range map[string]func(*api.Streamlit){
		"app":       func(a *api.Streamlit) { a.Spec.Name = "LIVE" },
		"account":   func(a *api.Streamlit) { a.Spec.ProviderRef.Name = "prod" },
		"namespace": func(a *api.Streamlit) { a.Spec.ProviderRef.Namespace = "prod" },
		"schema":    func(a *api.Streamlit) { a.Spec.SchemaName = new("PRIVATE") },
		"warehouse": func(a *api.Streamlit) { a.Spec.WarehouseName = new("PROD_WH") },
		"warehouse reference": func(a *api.Streamlit) {
			a.Spec.WarehouseName = nil
			a.Spec.WarehouseRef = &api.ObjectReference{Name: "prod"}
		},
		"role":       func(a *api.Streamlit) { a.Spec.UseRole = new("OTHER") },
		"egress":     func(a *api.Streamlit) { a.Spec.ExternalAccessIntegrations = []string{"PROD"} },
		"source":     func(a *api.Streamlit) { a.Spec.From = new("@PROD.APPS.STAGE/release") },
		"management": func(a *api.Streamlit) { a.Spec.ManagementPolicies = api.ManagementPolicies{} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := app.DeepCopy()
			change(bad)
			require.ErrorContains(t, check(bad), "streamlit-preview.snowplane")
		})
	}
}

type previewTestClient struct{ mockSnowflakeClient }

func (*previewTestClient) SessionIdentity(context.Context) (sf.SessionIdentity, error) {
	return sf.SessionIdentity{Account: "PREVIEW123", Region: "AWS_EU_CENTRAL_1", Role: "PREVIEW_INSPECTOR", User: "SVC_PREVIEW_INSPECTOR"}, nil
}

// Use the controller's actual preview status. Viewer and Snowflake checks
// are independent synthetic records, never claims about a live account.
func TestStreamlitPreviewReview(t *testing.T) {
	resetMocks()
	pc, app := previewManifests(t)
	ensureTestNamespace(t, app.Namespace)
	prod := app.DeepCopy()
	prod.Name, prod.Namespace, prod.Spec.Paused = "sales-live", testNamespace, true
	prod.Spec.Name = "SALES_LIVE"
	prod.Spec.DatabaseName = new("PRODUCTION")
	prod.Spec.ProviderRef.Name = "default-pc"
	require.NoError(t, k8sClient.Create(ctx, prod))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, prod)) })
	require.Eventually(t, func() bool {
		if k8sClient.Get(ctx, client.ObjectKeyFromObject(prod), prod) != nil {
			return false
		}
		synced := conditions.Get(prod, "Synced")
		return synced != nil && synced.Reason == api.ReasonReconcilePaused
	}, defaultTimeout, defaultInterval)
	before := prod.DeepCopy()

	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: pc.Spec.Credentials.SecretRef.Name, Namespace: pc.Namespace},
		Data: map[string][]byte{"privateKey": []byte("private-canary")}}
	require.NoError(t, k8sClient.Create(ctx, secret))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, secret)) })
	require.NoError(t, k8sClient.Create(ctx, &pc))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, &pc)) })
	setTestCredentialVersion(&pc)
	pc.Status.Identity = &api.ProviderIdentity{Account: "PREVIEW123", Region: "AWS_EU_CENTRAL_1"}
	pc.Status.ObservedGeneration = pc.Generation
	conditions.SetReady(&pc, "verified")
	require.NoError(t, k8sClient.Status().Update(ctx, &pc))

	var writes, productionReads atomic.Int32
	streamlitMockSvc.SetCreate(func(context.Context, sf.CreateStreamlitOptions) error { writes.Add(1); return nil })
	streamlitMockSvc.SetAlter(func(context.Context, sf.AlterStreamlitOptions) error { writes.Add(1); return nil })
	streamlitMockSvc.SetDrop(func(context.Context, sf.SchemaObjectIdentifier) error { writes.Add(1); return nil })
	streamlitMockSvc.SetObserve(func(_ context.Context, id sf.SchemaObjectIdentifier) (*sf.StreamlitObservation, error) {
		if id.DatabaseName() != "SANDBOX" || id.SchemaName() != "APPS" || id.Name() != "SALES_PREVIEW" {
			productionReads.Add(1)
			return nil, fmt.Errorf("unexpected target")
		}
		o := streamlitObservation("SALES_PREVIEW", "SANDBOX", "APPS", "PREVIEW_OWNER", "App.py")
		o.ShowOutput.OwnerRoleType = "ROLE"
		o.ShowOutput.QueryWarehouse = "PREVIEW_WH"
		o.DescribeOutput.QueryWarehouse = "PREVIEW_WH"
		o.DescribeOutput.Runtime = api.StreamlitRuntimeWarehouse
		o.DescribeOutput.VersionState = api.StreamlitLivePresent
		o.DescribeOutput.ExternalAccessState = api.StreamlitAccessNone
		return o, nil
	})
	require.NoError(t, k8sClient.Create(ctx, &app))
	key := client.ObjectKeyFromObject(&app)
	t.Cleanup(func() { _ = client.IgnoreNotFound(k8sClient.Delete(ctx, &app)) })
	require.Eventually(t, func() bool {
		return k8sClient.Get(ctx, key, &app) == nil && conditions.IsTrue(&app, api.TypeReady)
	}, defaultTimeout, defaultInterval)
	app.APIVersion, app.Kind = api.GroupVersion.String(), "Streamlit"
	pc.APIVersion, pc.Kind = api.GroupVersion.String(), "ProviderConfig"
	require.Equal(t, "Match", app.Status.Comparison.Outcome)
	require.True(t, conditions.IsTrue(&app, "LiveVersion"))
	require.Equal(t, metav1.ConditionUnknown, conditions.Get(&app, "ViewerReady").Status)

	read := func(file string) map[string]any {
		b, err := os.ReadFile("../../hack/" + file)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(b, &m))
		return m
	}
	approval := read("streamlit-approval.example.json")
	viewer := read("streamlit-viewer.example.json")
	now := time.Now().Unix()
	approval["approvedAt"], approval["expiresAt"] = now-1800, now+600
	approval["uid"], approval["generation"] = app.UID, app.Generation
	approval["providerUID"], approval["providerGeneration"], approval["credentialVersion"] = pc.UID, pc.Generation, pc.Status.CredentialVersion
	viewer["uid"], viewer["resourceVersion"], viewer["checkedAt"] = app.UID, app.ResourceVersion, now-1
	approvedFile := filepath.Join(t.TempDir(), "approval.json")
	check := func(pass bool) {
		t.Helper()
		body, err := json.Marshal(approval)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(approvedFile, body, 0o600))
		var inputs bytes.Buffer
		enc := json.NewEncoder(&inputs)
		for _, doc := range []any{app, pc, viewer} {
			require.NoError(t, enc.Encode(doc))
		}
		c := exec.CommandContext(t.Context(), "jq", "-cse", "--slurpfile", "approved", approvedFile, "-f", "../../hack/check-streamlit-preview.jq")
		c.Stdin = &inputs
		var stderr bytes.Buffer
		c.Stderr = &stderr
		out, err := c.Output()
		if pass {
			require.NoError(t, err, stderr.String())
			require.JSONEq(t, fmt.Sprintf(`["streamlit-preview","sales-42","%s","%s"]`, app.UID, app.ResourceVersion), string(out))
			require.Empty(t, stderr.String())
			return
		}
		require.Error(t, err)
		require.Empty(t, out)
		require.Contains(t, stderr.String(), "preview:")
		require.NotContains(t, stderr.String(), "private-canary")
	}
	check(true)
	for field, value := range map[string]any{
		"reviewID": "previous", "resourceVersion": "0", "checkedAt": now - 901, "uid": "other",
		"rendered": false, "liveFilesVerified": false, "restrictedRoleVerified": false, "fixtureVerified": false, "productionAccessDenied": false,
	} {
		old := viewer[field]
		viewer[field] = value
		check(false)
		viewer[field] = old
	}
	scope := viewer["scope"].(map[string]any)
	for field, value := range map[string]string{
		"account": "PROD", "database": "PRODUCTION", "warehouse": "PROD_WH", "viewerRole": "PREVIEW_OWNER",
		"viewerUser": "OTHER_VIEWER", "fixture": "private-canary", "artifactSHA256": strings.Repeat("a", 64), "mainFile": "app.py",
	} {
		old := scope[field]
		scope[field] = value
		check(false)
		scope[field] = old
	}
	trusted := approval["scope"].(map[string]any)
	for _, role := range []string{"ACCOUNTADMIN", "PREVIEW_OWNER", "PREVIEW_INSPECTOR"} {
		scope["viewerRole"], trusted["viewerRole"] = role, role
		check(false)
	}
	scope["viewerRole"], trusted["viewerRole"] = "PREVIEW_VIEWER", "PREVIEW_VIEWER"
	scope["viewerUser"], trusted["viewerUser"] = pc.Spec.User, pc.Spec.User
	check(false)
	scope["viewerUser"], trusted["viewerUser"] = "SALES_TESTER", "SALES_TESTER"
	approval["expiresAt"] = now - 1
	check(false)
	approval["expiresAt"] = now + 600
	snapshot := app.DeepCopy()
	for _, mutate := range []func(*api.Streamlit){
		func(a *api.Streamlit) { a.Status.DescribeOutput.ExternalAccessState = api.StreamlitAccessUnknown },
		func(a *api.Streamlit) { a.Status.DescribeOutput.ExternalAccessState = api.StreamlitAccessSecrets },
		func(a *api.Streamlit) { a.Status.DescribeOutput.ExternalAccessIntegrations = []string{"PROD"} },
		func(a *api.Streamlit) { a.Status.ShowOutput.Owner = "ACCOUNTADMIN" },
		func(a *api.Streamlit) { a.Status.DescribeOutput.VersionState = api.StreamlitVersionUnknown },
		func(a *api.Streamlit) { a.Status.DescribeOutput.Runtime = api.StreamlitRuntimeContainer },
		func(a *api.Streamlit) { a.Status.DescribeOutput.MainFile = "app.py" },
		func(a *api.Streamlit) { a.Status.Source.CredentialVersion = "rotated" },
		func(a *api.Streamlit) { a.Status.ShowOutput.QueryWarehouse = "PROD_WH" },
		func(a *api.Streamlit) { a.Spec.ProviderRef.Name = "production" },
		func(a *api.Streamlit) { a.Generation++ },
	} {
		mutate(&app)
		check(false)
		app = *snapshot.DeepCopy()
	}
	pc.Status.Identity.Account = "PRODUCTION"
	check(false)
	pc.Status.Identity.Account = "PREVIEW123"
	check(true)
	viewer["checkedAt"] = now + 600
	check(false)
	viewer["checkedAt"] = now - 1
	viewer["rendered"] = false
	check(false)
	require.NoError(t, k8sClient.Delete(ctx, &app))
	require.Eventually(t, func() bool { return isDeleted(key, &api.Streamlit{}) }, defaultTimeout, defaultInterval)
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(prod), prod))
	require.Equal(t, before.Spec, prod.Spec)
	require.Equal(t, before.ResourceVersion, prod.ResourceVersion)
	require.Zero(t, productionReads.Load())
	require.Zero(t, writes.Load())
}

func previewManifests(t *testing.T) (api.ProviderConfig, api.Streamlit) {
	t.Helper()
	f, err := os.Open("../../config/samples/streamlit-preview/review.yaml")
	require.NoError(t, err)
	defer f.Close()
	decoder := yaml.NewYAMLOrJSONDecoder(f, 4096)
	var pc api.ProviderConfig
	var app api.Streamlit
	require.NoError(t, decoder.Decode(&pc))
	require.NoError(t, decoder.Decode(&app))
	return pc, app
}
