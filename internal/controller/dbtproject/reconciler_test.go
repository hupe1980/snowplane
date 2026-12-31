package dbtproject

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

type fakeReader struct {
	calls int
	err   error
}

func (f *fakeReader) Observe(_ context.Context, _ snowflake.SchemaObjectIdentifier, expected snowflake.DBTProjectExpectation) (*snowflake.DBTProjectObservation, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if expected.Origin != "https://example.org/private-canary" || expected.Target != "private-canary" || expected.Runtime != "1.12.3" {
		return nil, errors.New("missing comparison inputs")
	}
	return &snowflake.DBTProjectObservation{State: "DeploymentObserved", Commit: expected.Commit}, nil
}

func dbtFixture() (*api.DBTProject, *api.GitRepository) {
	observe := true
	db, schema := "Db", "S"
	project := &api.DBTProject{
		ObjectMeta: metav1.ObjectMeta{Name: "project", Namespace: "default", Generation: 1},
		Spec: api.DBTProjectSpec{
			CommonSpec: api.CommonSpec{ProviderRef: api.ProviderReference{Name: "default-pc"}, DeletionPolicy: api.DeletionPolicyOrphan, ManagementPolicies: api.ManagementPolicies{ObserveOnly: &observe}},
			Name:       "P", DatabaseName: &db, SchemaName: &schema, Runtime: "1.12.3", Target: "private-canary", RepositoryRef: api.ObjectReference{Name: "repo"}, Commit: strings.Repeat("a", 40), ProjectDirectory: "orders",
		},
	}
	const url = "https://example.org/private-canary"
	repo := &api.GitRepository{
		ObjectMeta: metav1.ObjectMeta{Name: "repo", Namespace: "default", Generation: 1},
		Spec:       api.GitRepositorySpec{CommonSpec: project.Spec.CommonSpec, Name: "REPO", Origin: url},
		Status: api.GitRepositoryStatus{CommonStatus: api.CommonStatus{FullyQualifiedName: `"Db"."S"."REPO"`, ObservedGeneration: 1},
			ShowOutput: &api.GitRepositoryShowOutput{Name: "REPO", DatabaseName: db, SchemaName: schema, Origin: url, Owner: "private-canary"}},
	}
	conditions.SetReady(repo, "ok")
	return project, repo
}

func TestDBTProjectObservation(t *testing.T) {
	project, repo := dbtFixture()
	var logs strings.Builder
	logCtx := logr.NewContext(t.Context(), funcr.New(func(prefix, message string) { logs.WriteString(prefix + message) }, funcr.Options{Verbosity: 10}))
	repo.Spec.ProviderRef.Namespace = project.Namespace
	c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).
		WithStatusSubresource(&api.DBTProject{}, &api.GitRepository{}, &api.ProviderConfig{}).
		WithObjects(project, repo, testutil.NewTestPC("default"), testutil.NewTestSecret("default")).Build()
	reader := &fakeReader{}
	rec := record.NewFakeRecorder(50)
	adapter := newAdapter(c, rec)
	adapter.ServiceFactoryFn = func(context.Context, clientfactory.SnowflakeClient, string) (readerService, func(context.Context), error) {
		return reader, nil, nil
	}
	r := reconciler.NewGenericReconciler(c, testutil.NewTestClientFactory(), rec, nil, adapter)
	r.GVK = api.GroupVersion.WithKind("DBTProject")
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(project)}
	for range 4 {
		_, err := r.Reconcile(logCtx, req)
		require.NoError(t, err)
	}
	var result api.DBTProject
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, &result))
	require.Positive(t, reader.calls)
	require.True(t, conditions.IsTrue(&result, api.TypeReady))
	require.Nil(t, result.Status.Binding)
	require.Equal(t, "DeploymentObserved", result.Status.DeploymentState)
	require.Equal(t, project.Spec.Commit, result.Status.ObservedCommit)
	raw, err := json.Marshal(result.Status)
	require.NoError(t, err)
	for _, value := range []string{"private-canary", "https://", "buildSucceeded", "profile"} {
		require.NotContains(t, string(raw), value)
	}
	reader.err = snowflake.NewTerminalError(errors.New("private-canary"))
	_, err = r.Reconcile(logCtx, req)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-canary")
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, &result))
	require.Empty(t, result.Status.DeploymentState)
	require.Empty(t, result.Status.ObservedCommit)
	require.False(t, conditions.IsTrue(&result, api.TypeReady))
	raw, err = json.Marshal(result.Status)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private-canary")
	require.NotEmpty(t, logs.String())
	require.NotContains(t, logs.String(), "private-canary")
	for len(rec.Events) > 0 {
		require.NotContains(t, <-rec.Events, "private-canary")
	}
	before := reader.calls
	require.NoError(t, c.Delete(t.Context(), &result))
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, before, reader.calls)
}

func TestDBTProjectRejectsUntrustedSource(t *testing.T) {
	for name, change := range map[string]func(*api.DBTProject, *api.GitRepository){
		"stale":                  func(_ *api.DBTProject, g *api.GitRepository) { g.Generation++ },
		"swappedProjectProvider": func(p *api.DBTProject, _ *api.GitRepository) { p.Spec.ProviderRef.Name = "production" },
		"otherProvider":          func(_ *api.DBTProject, g *api.GitRepository) { g.Spec.ProviderRef.Name = "production" },
		"otherSchema":            func(_ *api.DBTProject, g *api.GitRepository) { g.Status.ShowOutput.SchemaName = "s" },
		"otherDatabase":          func(_ *api.DBTProject, g *api.GitRepository) { g.Status.ShowOutput.DatabaseName = "DB" },
		"missing":                func(_ *api.DBTProject, g *api.GitRepository) { g.Status.ShowOutput = nil },
		"changed": func(_ *api.DBTProject, g *api.GitRepository) {
			g.Status.ShowOutput.Origin = "https://other.invalid/private-canary"
		},
		"userinfo": func(_ *api.DBTProject, g *api.GitRepository) {
			g.Spec.Origin = "https://private-canary@example.org/repo"
			g.Status.ShowOutput.Origin = g.Spec.Origin
		},
	} {
		t.Run(name, func(t *testing.T) {
			project, repo := dbtFixture()
			change(project, repo)
			c := fake.NewClientBuilder().WithScheme(testutil.TestScheme()).WithObjects(repo).Build()
			a := newAdapter(c, record.NewFakeRecorder(5))
			require.NoError(t, a.PreReconcile(t.Context(), project))
			id, err := a.BuildIdentifier(project)
			require.NoError(t, err)
			reader := &fakeReader{}
			_, err = a.Observe(t.Context(), reader, id)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-canary")
			require.Zero(t, reader.calls)
		})
	}
}

func TestDBTProjectRefusesWrites(t *testing.T) {
	a := newAdapter(nil, nil)
	require.ErrorIs(t, a.CreateFn(t.Context(), nil, nil, nil), errReadOnly)
	require.ErrorIs(t, a.DropFn(t.Context(), nil, nil), errReadOnly)
	require.ErrorIs(t, a.AlterFn(t.Context(), nil, nil), errReadOnly)
	_, err := a.BuildAlterOptsFn(t.Context(), nil, nil, nil)
	require.ErrorIs(t, err, errReadOnly)
}

func TestRejectUnsafeDBTIntent(t *testing.T) {
	for _, mutate := range []func(*api.DBTProjectSpec){
		func(s *api.DBTProjectSpec) { s.ManagementPolicies.ObserveOnly = nil },
		func(s *api.DBTProjectSpec) { v := true; s.ManagementPolicies.CreateOrAlter = &v },
		func(s *api.DBTProjectSpec) { s.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt },
		func(s *api.DBTProjectSpec) { s.ManagementPolicies.AdoptionPolicy = "unsupported" },
		func(s *api.DBTProjectSpec) { s.DeletionPolicy = api.DeletionPolicyDelete },
		func(s *api.DBTProjectSpec) { s.RepositoryRef.Namespace = "prod" },
		func(s *api.DBTProjectSpec) { s.ProjectDirectory = "../prod" },
		func(s *api.DBTProjectSpec) { s.ProjectDirectory = strings.Repeat("x", 513) },
		func(s *api.DBTProjectSpec) { s.Commit = "main" },
		func(s *api.DBTProjectSpec) { s.Runtime = "latest" },
	} {
		project, _ := dbtFixture()
		mutate(&project.Spec)
		require.Error(t, project.Spec.Validate())
	}
}
