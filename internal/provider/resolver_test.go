package provider

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

func testScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(s))
	utilruntime.Must(snowplanev1alpha1.AddToScheme(s))

	return s
}

type testConditionedObject = snowplanev1alpha1.Database

func TestResolveClientReportsRateLimitDeadline(t *testing.T) {
	t.Parallel()
	pc := newReadyPC("default")
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(pc).Build()
	factory := clientfactory.NewClientFactory()
	defer factory.Close()
	limit := ratelimit.New(ratelimit.Options{QPS: 0.01, Burst: 1})
	_, _, err := limit.Wait(t.Context(), ProviderCacheKey(pc.Namespace, pc.Name), "database")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	obj := &testConditionedObject{}
	_, err = ResolveClient(ctx, c, factory, obj,
		snowplanev1alpha1.ProviderReference{Name: pc.Name}, pc.Namespace, limit, nil, "database")
	require.ErrorContains(t, err, "rate limit wait")
	ready := conditions.Get(obj, snowplanev1alpha1.TypeReady)
	require.NotNil(t, ready)
	require.Equal(t, snowplanev1alpha1.ReasonDependencyWait, ready.Reason)
}

func TestResolveClientRechecksProviderAfterQueueing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		pc := newReadyPC("default")
		pc.Finalizers = []string{"test.example.org/in-use"}
		c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(pc).Build()
		factory := clientfactory.NewClientFactory()
		defer factory.Close()
		limit := ratelimit.New(ratelimit.Options{QPS: 1, Burst: 1})
		_, _, err := limit.Wait(ctx, ProviderCacheKey(pc.Namespace, pc.Name), "database")
		require.NoError(t, err)
		result := make(chan error, 1)
		go func() {
			_, err := ResolveClient(ctx, c, factory, &testConditionedObject{},
				snowplanev1alpha1.ProviderReference{Name: pc.Name}, pc.Namespace, limit, nil, "database")
			result <- err
		}()
		synctest.Wait() // The request is blocked waiting for the next token.
		require.NoError(t, c.Delete(ctx, pc))
		require.ErrorIs(t, <-result, ErrProviderConfigNotReady)
	})
}

func newReadyPC(namespace string) *snowplanev1alpha1.ProviderConfig {
	pc := &snowplanev1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default-pc",
			Namespace: namespace,
		},
		Spec: snowplanev1alpha1.ProviderConfigSpec{
			Account:            "acct",
			User:               "user",
			Region:             "us-east-1",
			Role:               "SYSADMIN",
			Warehouse:          "WH",
			AuthenticationType: snowplanev1alpha1.AuthenticationTypeUsernamePassword,
			Credentials: snowplanev1alpha1.ProviderCredentials{
				SecretRef: &snowplanev1alpha1.SecretKeyReference{
					Name:      "snowflake-creds",
					Namespace: namespace,
					Key:       "password",
				},
			},
		},
	}
	conditions.SetReady(pc, "ok")

	return pc
}

func newTestSecret(namespace string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "snowflake-creds",
			Namespace: namespace,
		},
		Data: map[string][]byte{
			"password": []byte("s3cret"),
		},
	}
}

func TestResolveClient_Success(t *testing.T) {
	t.Parallel()

	pc := newReadyPC("default")
	secret := newTestSecret("default")

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc, secret).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return &fakeSnowflakeClient{}, nil
	})

	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	resolved, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.NoError(t, err)
	assert.NotNil(t, resolved.Client)
	assert.Equal(t, "default-pc", resolved.Name)
	assert.Equal(t, "default/default-pc", resolved.CacheKey)
	assert.Equal(t, "acct", resolved.Account)
}

func TestDenyRemoteProviderBeforeCredentials(t *testing.T) {
	for _, list := range [][]string{nil, {"*"}, {"team-a"}, {"team-a", "*"}} {
		pc := newReadyPC("system")
		pc.Spec.AllowedNamespaces = list
		c := fake.NewClientBuilder().WithScheme(testScheme()).WithRuntimeObjects(pc).Build()
		obj := &testConditionedObject{}
		_, err := ResolveClient(context.Background(), c, nil, obj, snowplanev1alpha1.ProviderReference{Name: pc.Name, Namespace: pc.Namespace}, "team-a", nil, nil, "test")
		require.ErrorContains(t, err, "namespace not allowed")
	}
}

func TestCredentialsStayLocal(t *testing.T) {
	pc := newReadyPC("system")
	pc.Spec.Credentials.SecretRef.Namespace = "other"
	_, _, err := LoadConfig(context.Background(), nil, pc)
	require.ErrorContains(t, err, "provider namespace")
}

func TestResolveClient_AllowedDatabases_Propagated(t *testing.T) {
	t.Parallel()

	pc := newReadyPC("default")
	pc.Spec.AllowedDatabases = []string{"ANALYTICS", "RAW"}
	pc.Spec.AllowedSchemas = []string{"ANALYTICS.PUBLIC"}
	secret := newTestSecret("default")

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc, secret).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return &fakeSnowflakeClient{}, nil
	})

	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	resolved, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.NoError(t, err)
	assert.Equal(t, []string{"ANALYTICS", "RAW"}, resolved.AllowedDatabases)
	assert.Equal(t, []string{"ANALYTICS.PUBLIC"}, resolved.AllowedSchemas)
}

func TestIsDatabaseAllowed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		resolved *ResolvedProvider
		database string
		want     bool
	}{
		{"empty_allows_all", &ResolvedProvider{}, "ANY", true},
		{"wildcard", &ResolvedProvider{AllowedDatabases: []string{"*"}}, "ANY", true},
		{"match", &ResolvedProvider{AllowedDatabases: []string{"ANALYTICS"}}, "ANALYTICS", true},
		{"case_sensitive", &ResolvedProvider{AllowedDatabases: []string{"Analytics"}}, "ANALYTICS", false},
		{"quoted", &ResolvedProvider{AllowedDatabases: []string{"Analytics"}}, `"Analytics"`, true},
		{"escaped_quote", &ResolvedProvider{AllowedDatabases: []string{`D"B`}}, `"D""B"`, true},
		{"denied", &ResolvedProvider{AllowedDatabases: []string{"ANALYTICS"}}, "RAW", false},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, IsDatabaseAllowed(tt.resolved, tt.database), tt.name)
	}
}

func TestIsSchemaAllowed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		resolved *ResolvedProvider
		database string
		schema   string
		want     bool
	}{
		{"empty_allows_all", &ResolvedProvider{}, "DB", "S", true},
		{"wildcard", &ResolvedProvider{AllowedSchemas: []string{"*"}}, "DB", "S", true},
		{"fqn_match", &ResolvedProvider{AllowedSchemas: []string{"DB.PUBLIC"}}, "DB", "PUBLIC", true},
		{"fqn_case_sensitive", &ResolvedProvider{AllowedSchemas: []string{"db.public"}}, "DB", "PUBLIC", false},
		{"quoted_reference", &ResolvedProvider{AllowedSchemas: []string{"Db.MySchema"}}, `"Db"`, `"Db"."MySchema"`, true},
		{"mixed_reference", &ResolvedProvider{AllowedSchemas: []string{"Db.MySchema"}}, "Db", `"Db"."MySchema"`, true},
		{"quoted_name_only", &ResolvedProvider{AllowedSchemas: []string{"Db.MySchema"}}, `"Db"`, `"MySchema"`, true},
		{"wrong_case", &ResolvedProvider{AllowedSchemas: []string{"Db.MySchema"}}, `"Db"`, `"Db"."myschema"`, false},
		{"wrong_parent", &ResolvedProvider{}, "Db", `"Other"."MySchema"`, false},
		{"fqn_wrong_db", &ResolvedProvider{AllowedSchemas: []string{"DB.PUBLIC"}}, "OTHER", "PUBLIC", false},
		{"name_only", &ResolvedProvider{AllowedSchemas: []string{"PUBLIC"}}, "ANY", "PUBLIC", true},
		{"name_only_denied", &ResolvedProvider{AllowedSchemas: []string{"PUBLIC"}}, "DB", "STAGING", false},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, IsSchemaAllowed(tt.resolved, tt.database, tt.schema), tt.name)
	}
}

func TestScopePolicyUsesSameNamesForDirectObjectsAndReferences(t *testing.T) {
	t.Parallel()
	const database, schema = `Data"Base`, "MixedCase"
	policy := &ResolvedProvider{
		AllowedDatabases: []string{database},
		AllowedSchemas:   []string{database + "." + schema},
	}
	db := &snowplanev1alpha1.Database{}
	db.Spec.Name = database
	require.True(t, IsDatabaseAllowed(policy, db.GetScopeDatabaseName()))
	require.Empty(t, db.GetScopeSchemaName())

	sc := &snowplanev1alpha1.Schema{}
	sc.Status.DatabaseName = snowflake.NewAccountObjectIdentifier(database).FullyQualifiedName()
	sc.Spec.Name = schema
	require.True(t, IsSchemaAllowed(policy, sc.GetScopeDatabaseName(), sc.GetScopeSchemaName()))
	sc.Spec.Name = "MIXEDCASE"
	require.False(t, IsSchemaAllowed(policy, sc.GetScopeDatabaseName(), sc.GetScopeSchemaName()))

	table := &snowplanev1alpha1.Table{}
	table.Status.DatabaseName = sc.Status.DatabaseName
	table.Status.SchemaName = snowflake.NewDatabaseObjectIdentifier(database, schema).FullyQualifiedName()
	require.True(t, IsSchemaAllowed(policy, table.GetScopeDatabaseName(), table.GetScopeSchemaName()))
	table.Status.SchemaName = snowflake.NewDatabaseObjectIdentifier("Other", schema).FullyQualifiedName()
	require.False(t, IsSchemaAllowed(policy, table.GetScopeDatabaseName(), table.GetScopeSchemaName()))
}

func TestResolveClient_ProviderConfigNotFound(t *testing.T) {
	t.Parallel()

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		Build()

	factory := clientfactory.NewClientFactory()
	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "missing-pc"}

	_, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fetching ProviderConfig")

	// Should set NotReady condition
	cond := conditions.Get(obj, snowplanev1alpha1.TypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, snowplanev1alpha1.ReasonDependencyWait, cond.Reason)
}

func TestResolveClient_ProviderConfigNotReady(t *testing.T) {
	t.Parallel()

	pc := &snowplanev1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "default-pc",
			Namespace: "default",
		},
	}
	// Not setting Ready condition — it's not ready.

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc).
		Build()

	factory := clientfactory.NewClientFactory()
	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	_, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrProviderConfigNotReady)

	cond := conditions.Get(obj, snowplanev1alpha1.TypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, snowplanev1alpha1.ReasonDependencyWait, cond.Reason)
}

func TestResolveClient_SecretNotFound(t *testing.T) {
	t.Parallel()

	pc := newReadyPC("default")

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewClientFactory()
	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	_, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fetching secret")

	cond := conditions.Get(obj, snowplanev1alpha1.TypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, snowplanev1alpha1.ReasonCredentialsError, cond.Reason)
}

func TestResolveClient_SecretMissingKey(t *testing.T) {
	t.Parallel()

	pc := newReadyPC("default")
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "snowflake-creds",
			Namespace: "default",
		},
		Data: map[string][]byte{
			"wrong-key": []byte("value"),
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc, secret).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewClientFactory()
	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	_, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "password")
}

func TestResolveClient_FactoryGetOrCreateFailure(t *testing.T) {
	t.Parallel()

	pc := newReadyPC("default")
	secret := newTestSecret("default")

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc, secret).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return nil, fmt.Errorf("driver init failed")
	})

	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	_, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "driver init failed")

	cond := conditions.Get(obj, snowplanev1alpha1.TypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, snowplanev1alpha1.ReasonReconcileError, cond.Reason)
}

func TestProviderCacheKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		namespace string
		name      string
		want      string
	}{
		{"default", "default", "default/default"},
		{"team-a", "my-pc", "team-a/my-pc"},
		{"system", "default", "system/default"},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, ProviderCacheKey(tt.namespace, tt.name))
	}
}

func TestResolveClient_NamespaceIsolation(t *testing.T) {
	t.Parallel()

	// Two ProviderConfigs with the same name in different namespaces
	// must produce different cache keys (C-3 fix).
	pcA := newReadyPC("team-a")
	pcA.Name = "default"
	pcA.Spec.Account = "acct-a"

	pcB := newReadyPC("team-b")
	pcB.Name = "default"
	pcB.Spec.Account = "acct-b"

	secretA := newTestSecret("team-a")
	secretB := newTestSecret("team-b")

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pcA, pcB, secretA, secretB).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return &fakeSnowflakeClient{}, nil
	})

	// Resolve for team-a
	objA := &testConditionedObject{}
	refA := snowplanev1alpha1.ProviderReference{Name: "default", Namespace: "team-a"}

	resolvedA, err := ResolveClient(context.Background(), c, factory, objA, refA, "team-a", nil, nil, "test")
	require.NoError(t, err)
	assert.Equal(t, "team-a/default", resolvedA.CacheKey)
	assert.Equal(t, "acct-a", resolvedA.Account)

	// Resolve for team-b
	objB := &testConditionedObject{}
	refB := snowplanev1alpha1.ProviderReference{Name: "default", Namespace: "team-b"}

	resolvedB, err := ResolveClient(context.Background(), c, factory, objB, refB, "team-b", nil, nil, "test")
	require.NoError(t, err)
	assert.Equal(t, "team-b/default", resolvedB.CacheKey)
	assert.Equal(t, "acct-b", resolvedB.Account)

	// Cache keys must differ
	assert.NotEqual(t, resolvedA.CacheKey, resolvedB.CacheKey)
}

func TestIsRefNamespaceAllowed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		resolved *ResolvedProvider
		sourceNS string
		targetNS string
		want     bool
	}{
		{"local_only", &ResolvedProvider{}, "team-a", "infra", false},
		{"same_ns_always_allowed", &ResolvedProvider{AllowedRefNamespaces: []string{"SAME"}}, "team-a", "team-a", true},
		{"empty_target_always_allowed", &ResolvedProvider{AllowedRefNamespaces: []string{"SAME"}}, "team-a", "", true},
		{"wildcard", &ResolvedProvider{AllowedRefNamespaces: []string{"*"}}, "team-a", "infra", false},
		{"SAME_denies_cross_ns", &ResolvedProvider{AllowedRefNamespaces: []string{"SAME"}}, "team-a", "infra", false},
		{"explicit_match", &ResolvedProvider{AllowedRefNamespaces: []string{"infra", "shared"}}, "team-a", "infra", true},
		{"explicit_denied", &ResolvedProvider{AllowedRefNamespaces: []string{"infra", "shared"}}, "team-a", "forbidden", false},
		{"mixed_SAME_explicit", &ResolvedProvider{AllowedRefNamespaces: []string{"SAME", "infra"}}, "team-a", "infra", true},
		{"mixed_SAME_denied", &ResolvedProvider{AllowedRefNamespaces: []string{"SAME", "infra"}}, "team-a", "other", false},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, IsRefNamespaceAllowed(tt.resolved, tt.sourceNS, tt.targetNS), tt.name)
	}
}

func TestResolveClient_AllowedRefNamespaces_Propagated(t *testing.T) {
	t.Parallel()

	pc := newReadyPC("default")
	pc.Spec.AllowedRefNamespaces = []string{"infra", "shared"}
	secret := newTestSecret("default")

	c := fake.NewClientBuilder().
		WithScheme(testScheme()).
		WithRuntimeObjects(pc, secret).
		WithStatusSubresource(&snowplanev1alpha1.ProviderConfig{}).
		Build()

	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, _ snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return &fakeSnowflakeClient{}, nil
	})

	obj := &testConditionedObject{}
	ref := snowplanev1alpha1.ProviderReference{Name: "default-pc"}

	resolved, err := ResolveClient(context.Background(), c, factory, obj, ref, "default", nil, nil, "test")
	require.NoError(t, err)
	assert.Equal(t, []string{"infra", "shared"}, resolved.AllowedRefNamespaces)
}

// fakeSnowflakeClient implements clientfactory.SnowflakeClient for tests.
type fakeSnowflakeClient struct{}

func (f *fakeSnowflakeClient) Ping(_ context.Context) error { return nil }
func (f *fakeSnowflakeClient) Close() error                 { return nil }
func (f *fakeSnowflakeClient) Exec(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}
func (f *fakeSnowflakeClient) QueryRow(_ context.Context, _ string, _ ...any) *snowflake.Row {
	return nil
}
func (f *fakeSnowflakeClient) Query(_ context.Context, _ string, _ ...any) (*sql.Rows, error) {
	return nil, nil
}
func (f *fakeSnowflakeClient) WithRole(_ context.Context, _ string) (*snowflake.Client, func(context.Context), error) {
	return nil, nil, nil
}

func TestResolveClientChecksCurrentGenerationAndRoleBeforeCredentials(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		role        string
		override    string
		stale       bool
		terminating bool
		reason      string
	}{
		{name: "stale readiness", role: "SYSADMIN", stale: true, reason: snowplanev1alpha1.ReasonDependencyWait},
		{name: "terminating but still ready", role: "SYSADMIN", terminating: true, reason: snowplanev1alpha1.ReasonDependencyWait},
		{name: "removed provider role", role: "ACCOUNTADMIN", override: "SYSADMIN", reason: snowplanev1alpha1.ReasonRoleNotAllowed},
		{name: "implicit provider role", reason: snowplanev1alpha1.ReasonRoleNotAllowed},
		{name: "denied resource role", role: "SYSADMIN", override: "ACCOUNTADMIN", reason: snowplanev1alpha1.ReasonRoleNotAllowed},
		{name: "allowed resource role", role: "SYSADMIN", override: "USERADMIN", reason: snowplanev1alpha1.ReasonCredentialsError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pc := newReadyPC("test")
			pc.Spec.Role = tc.role
			if tc.stale {
				pc.Generation++
			}
			if tc.terminating {
				now := metav1.Now()
				pc.DeletionTimestamp = &now
				pc.Finalizers = []string{"example.org/finalizer"}
			}
			db := &snowplanev1alpha1.Database{}
			if tc.override != "" {
				db.Spec.UseRole = &tc.override
			}
			c := fake.NewClientBuilder().WithScheme(testScheme()).WithRuntimeObjects(pc).Build()
			f := clientfactory.NewClientFactory().WithAllowedRoles(map[string]bool{"SYSADMIN": true, "USERADMIN": true})
			defer f.Close()
			_, err := ResolveClient(t.Context(), c, f, db, snowplanev1alpha1.ProviderReference{Name: pc.Name}, pc.Namespace, nil, nil, "db")
			require.Error(t, err)
			ready := conditions.Get(db, snowplanev1alpha1.TypeReady)
			require.NotNil(t, ready)
			require.Equal(t, tc.reason, ready.Reason)
		})
	}
}

func TestResolveClientUsesApprovedRoleAndRegion(t *testing.T) {
	t.Parallel()
	for _, restricted := range []bool{false, true} {
		pc := newReadyPC("test")
		pc.Spec.Role = "DataAdmin"
		override := "DataWriter"
		db := &snowplanev1alpha1.Database{}
		db.Spec.UseRole = &override
		c := fake.NewClientBuilder().WithScheme(testScheme()).WithRuntimeObjects(pc, newTestSecret("test")).Build()
		var connectionRole string
		f := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, cfg snowflake.Config) (clientfactory.SnowflakeClient, error) {
			connectionRole = cfg.Role
			return &fakeSnowflakeClient{}, nil
		})
		if restricted {
			f.WithAllowedRoles(map[string]bool{"DATAADMIN": true, "DATAWRITER": true})
		}
		resolved, err := ResolveClient(t.Context(), c, f, db, snowplanev1alpha1.ProviderReference{Name: pc.Name}, pc.Namespace, nil, nil, "db")
		f.Close()
		require.NoError(t, err)
		require.Equal(t, pc.Spec.Region, resolved.Region)
		if restricted {
			require.Equal(t, "DATAADMIN", connectionRole)
			require.Equal(t, "DATAWRITER", resolved.UseRole)
		} else {
			require.Equal(t, pc.Spec.Role, connectionRole)
			require.Equal(t, override, resolved.UseRole)
		}
	}
}
