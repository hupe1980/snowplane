package provider

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
)

type reportingClient struct {
	fakeSnowflakeClient
	id snowflake.SessionIdentity
}

func (c *reportingClient) SessionIdentity(context.Context) (snowflake.SessionIdentity, error) {
	return c.id, nil
}

func TestDelegatedSchema(t *testing.T) {
	pc := newReadyPC("platform")
	pc.UID = "orders-provider"
	pc.Spec.Role = "ORDERS_BUILDER"
	pc.Spec.AllowedNamespaces = []string{"orders"}
	pc.Spec.AllowedRefNamespaces = []string{"platform"}
	pc.Spec.AllowedDatabases = []string{"PRODUCT"}
	pc.Spec.AllowedSchemas = []string{"PRODUCT.ORDERS"}
	pc.Spec.Delegation = &api.SchemaDelegation{NamespaceUID: "uid-a", DatabaseUID: "parent", DatabaseRef: "product", AccountLocator: "ACCOUNT_A", Region: "AWS_EU_CENTRAL_1"}
	pc.Status.Identity = &api.ProviderIdentity{Account: "ACCOUNT_A", Region: "AWS_EU_CENTRAL_1"}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "orders", UID: "uid-a"}}
	key := newTestSecret("platform")
	key.UID = "credential"
	key.ResourceVersion = "1"
	pc.Status.CredentialVersion = (&CredentialRevision{uid: key.UID, version: key.ResourceVersion}).Version()
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithRuntimeObjects(pc, ns, key).Build()
	obj := &api.Schema{ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "orders"}}
	obj.Spec.Name = "ORDERS"
	obj.Spec.ProviderRef = api.ProviderReference{Name: pc.Name, Namespace: pc.Namespace}
	obj.Spec.DatabaseRef = &api.ObjectReference{Name: "product", Namespace: "platform"}
	conn := &reportingClient{id: snowflake.SessionIdentity{Account: "ACCOUNT_A", Region: "AWS_EU_CENTRAL_1", User: "BOT", Role: pc.Spec.Role}}
	factory := clientfactory.NewTestClientFactoryWithFn(func(context.Context, snowflake.Config) (clientfactory.SnowflakeClient, error) { return conn, nil })
	defer factory.Close()
	ctx := t.Context()
	got, err := ResolveClient(ctx, c, factory, obj, obj.Spec.ProviderRef, obj.Namespace, nil, nil, "schema")
	require.NoError(t, err)
	require.Equal(t, "ACCOUNT_A", got.Account)
	require.Equal(t, "parent", got.ParentUID)
	require.NoError(t, got.Revalidate(ctx, c))
	for name, change := range map[string]func(*api.Schema){
		"role":         func(o *api.Schema) { o.Spec.UseRole = ptr.To("ADMIN") },
		"raw":          func(o *api.Schema) { o.Spec.DatabaseRef = nil; o.Spec.DatabaseName = ptr.To("PRODUCT") },
		"other parent": func(o *api.Schema) { o.Spec.DatabaseRef.Name = "other" },
		"other schema": func(o *api.Schema) { o.Spec.Name = "BILLING" },
		"adopt":        func(o *api.Schema) { o.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt },
		"delete":       func(o *api.Schema) { o.Spec.DeletionPolicy = api.DeletionPolicyDelete },
		"access":       func(o *api.Schema) { o.Spec.ManagedAccess = ptr.To(false) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := obj.DeepCopy()
			change(candidate)
			ok, err := permitted(ctx, c, pc, candidate, candidate.Namespace)
			require.NoError(t, err)
			require.False(t, ok)
		})
	}
	ok, err := permitted(ctx, c, pc, &api.SQLStatement{}, "orders")
	require.NoError(t, err)
	require.False(t, ok)
	replacement := ns.DeepCopy()
	replacement.UID = "uid-b"
	fresh := fake.NewClientBuilder().WithScheme(testScheme()).WithRuntimeObjects(pc, replacement, key).Build()
	require.Error(t, got.Revalidate(ctx, fresh))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(key), key))
	key.Labels = map[string]string{"rotation": "pending"}
	require.NoError(t, c.Update(ctx, key))
	require.ErrorIs(t, got.Revalidate(ctx, c), ErrProviderConfigNotReady)
	_, err = ResolveClient(ctx, c, factory, obj, obj.Spec.ProviderRef, obj.Namespace, nil, nil, "schema")
	require.ErrorIs(t, err, ErrProviderConfigNotReady)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pc), pc))
	pc.Status.CredentialVersion = (&CredentialRevision{uid: key.UID, version: key.ResourceVersion}).Version()
	require.NoError(t, c.Update(ctx, pc))
	got, err = ResolveClient(ctx, c, factory, obj, obj.Spec.ProviderRef, obj.Namespace, nil, nil, "schema")
	require.NoError(t, err)
	require.NoError(t, got.Revalidate(ctx, c))
	key.Data["password"] = []byte("rotated")
	require.NoError(t, c.Update(ctx, key))
	require.Error(t, got.Revalidate(ctx, c))
	conn.id.Account = "ACCOUNT_B"
	_, err = VerifiedIdentity(ctx, conn, pc)
	require.Error(t, err)
}

func TestCredentialContinuity(t *testing.T) {
	t.Parallel()
	cfg := snowflake.Config{Account: "alias", User: "BOT"}
	first := &CredentialRevision{uid: "secret-a", version: "10"}
	edited := &CredentialRevision{uid: "secret-a", version: "11"}
	replacement := &CredentialRevision{uid: "secret-b", version: "11"}
	require.NotEqual(t, first.Version(), edited.Version())
	require.NotEqual(t, edited.Version(), replacement.Version())
	require.NotContains(t, first.Version(), "secret-a")
	require.Equal(t, "workload-identity", (*CredentialRevision)(nil).Version())
	hash := ComputeHash(cfg, "one", first)
	require.Equal(t, hash, ComputeHash(cfg, "one", edited))
	require.NotEqual(t, hash, ComputeHash(cfg, "one", replacement))
	require.NotEqual(t, hash, ComputeHash(cfg, "two", first))
}
