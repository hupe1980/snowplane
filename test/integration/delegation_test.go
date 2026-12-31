//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/provider"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

type tenantSession struct{ mockSnowflakeClient }

func (*tenantSession) SessionIdentity(context.Context) (snowflake.SessionIdentity, error) {
	return snowflake.SessionIdentity{Account: "A123", Region: "AWS_EU_CENTRAL_1", Role: "ORDERS_SCHEMA", User: "BOT"}, nil
}

func TestDelegationRevocation(t *testing.T) {
	ctx := t.Context()
	ns := func() *corev1.Namespace {
		n := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "isolated-"}}
		require.NoError(t, k8sClient.Create(ctx, n))
		return n
	}
	platform, orders, billing := ns(), ns(), ns()
	pc := testutil.NewTestPC(platform.Name)
	pc.Spec.Role = "ORDERS_SCHEMA"
	pc.Spec.AllowedNamespaces = []string{orders.Name}
	pc.Spec.AllowedDatabases = []string{"PRODUCT"}
	pc.Spec.AllowedSchemas = []string{"PRODUCT.ORDERS"}
	pc.Spec.AllowedRefNamespaces = []string{platform.Name}
	pc.Spec.Delegation = &api.SchemaDelegation{NamespaceUID: string(orders.UID), DatabaseUID: "parent-uid", DatabaseRef: "product", AccountLocator: "A123", Region: "AWS_EU_CENTRAL_1"}
	require.NoError(t, k8sClient.Create(ctx, pc, client.FieldValidation(metav1.FieldValidationStrict)))
	secret := testutil.NewTestSecret(platform.Name)
	require.NoError(t, k8sClient.Create(ctx, secret))
	setTestCredentialVersion(pc)
	pc.Status.Identity = &api.ProviderIdentity{Account: "A123", Region: "AWS_EU_CENTRAL_1"}
	pc.Status.ObservedGeneration = pc.Generation
	conditions.SetReady(pc, "verified")
	require.NoError(t, k8sClient.Status().Update(ctx, pc))
	factory := clientfactory.NewTestClientFactoryWithFn(func(context.Context, snowflake.Config) (clientfactory.SnowflakeClient, error) {
		return &tenantSession{}, nil
	})
	defer factory.Close()
	obj := &api.Schema{ObjectMeta: metav1.ObjectMeta{Namespace: orders.Name, Name: "orders"}}
	obj.Spec.Name = "ORDERS"
	obj.Spec.ProviderRef = api.ProviderReference{Name: pc.Name, Namespace: platform.Name}
	obj.Spec.DatabaseRef = &api.ObjectReference{Name: "product", Namespace: platform.Name}
	resolve := func(obj *api.Schema) (*provider.ResolvedProvider, error) {
		return provider.ResolveClient(ctx, k8sClient, factory, obj, obj.Spec.ProviderRef, obj.Namespace, nil, nil, "schema")
	}
	foreign := obj.DeepCopy()
	foreign.Namespace = billing.Name
	_, err := resolve(foreign)
	require.Error(t, err)
	for _, mutate := range []func(*api.Schema){
		func(s *api.Schema) { s.Spec.UseRole = testutil.Ptr("OTHER") },
		func(s *api.Schema) { s.Spec.DatabaseRef = nil; s.Spec.DatabaseName = testutil.Ptr("PRODUCT") },
		func(s *api.Schema) { s.Spec.DatabaseRef.Name = "other" },
		func(s *api.Schema) { s.Spec.DatabaseRef.Namespace = billing.Name },
		func(s *api.Schema) { s.Spec.ManagedAccess = testutil.Ptr(true) },
		func(s *api.Schema) { s.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt },
	} {
		denied := obj.DeepCopy()
		mutate(denied)
		_, err := resolve(denied)
		require.Error(t, err)
	}
	result, err := resolve(obj)
	require.NoError(t, err)
	require.Equal(t, "A123", result.Account)
	require.Equal(t, "parent-uid", result.ParentUID)
	require.NoError(t, result.Revalidate(ctx, k8sClient))
	// Even a byte-identical credential replacement invalidates pending work.
	secret.Finalizers = []string{"example.org/rotation"}
	require.NoError(t, k8sClient.Update(ctx, secret))
	require.ErrorIs(t, result.Revalidate(ctx, k8sClient), provider.ErrProviderConfigNotReady)
	_, err = resolve(obj)
	require.ErrorIs(t, err, provider.ErrProviderConfigNotReady)
	setTestCredentialVersion(pc)
	require.NoError(t, k8sClient.Status().Update(ctx, pc))
	result, err = resolve(obj)
	require.NoError(t, err)
	require.NoError(t, k8sClient.Delete(ctx, secret))
	require.ErrorIs(t, result.Revalidate(ctx, k8sClient), provider.ErrProviderConfigNotReady)
	_, err = resolve(obj)
	require.Error(t, err)
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(secret), secret))
	secret.Finalizers = nil
	require.NoError(t, k8sClient.Update(ctx, secret))
	replacement := testutil.NewTestSecret(platform.Name)
	require.NoError(t, k8sClient.Create(ctx, replacement))
	require.NotEqual(t, secret.UID, replacement.UID)
	require.ErrorIs(t, result.Revalidate(ctx, k8sClient), provider.ErrProviderConfigNotReady)
	_, err = resolve(obj)
	require.ErrorIs(t, err, provider.ErrProviderConfigNotReady)
	setTestCredentialVersion(pc)
	require.NoError(t, k8sClient.Status().Update(ctx, pc))
	result, err = resolve(obj)
	require.NoError(t, err)
	require.NoError(t, result.Revalidate(ctx, k8sClient))

	// Revoke between the observation and the final dispatch check. The stale
	// Ready condition and the previously cached connection must both be unusable.
	pc.Spec.Delegation = nil
	require.NoError(t, k8sClient.Update(ctx, pc))
	require.ErrorIs(t, result.Revalidate(ctx, k8sClient), provider.ErrProviderConfigNotReady)
	_, err = resolve(obj)
	require.Error(t, err)
	for _, grant := range []string{"*", "SAME"} {
		pc.Spec.AllowedNamespaces = []string{grant}
		require.Error(t, k8sClient.Update(ctx, pc, client.DryRunAll))
	}
}
