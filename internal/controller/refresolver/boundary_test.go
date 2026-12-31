package refresolver

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

func TestVerifiedParent(t *testing.T) {
	identity := api.ProviderIdentity{Account: "TEST", Region: "AWS_EU_CENTRAL_1"}
	db := readyDB("product", "platform", `"PRODUCT"`)
	db.UID = "parent"
	db.Spec.ProviderRef.Name = "platform"
	db.Status.Source = &api.ObservationSource{ProviderIdentity: identity, ProviderUID: "provider", ProviderGeneration: 7, CredentialVersion: "revision-a", ResourceUID: "parent"}
	pc := &api.ProviderConfig{ObjectMeta: metav1.ObjectMeta{Name: "platform", Namespace: "platform", UID: "provider", Generation: 7}}
	pc.Status.Identity = &identity
	pc.Status.CredentialVersion = "revision-a"
	conditions.SetReady(pc, "verified")
	child := &api.Schema{ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "orders", UID: "child"}}
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithRuntimeObjects(pc, db, child).Build()
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(child), child))
	ctx := WithAllowedRefNamespaces(t.Context(), []string{"platform"})
	ref := api.ObjectReference{Name: db.Name, Namespace: db.Namespace}
	boundary := func(target api.ProviderIdentity, uid string) context.Context {
		return WithBoundary(ctx, c, target, uid, func(context.Context, client.Reader) error { return nil })
	}
	for _, bad := range []context.Context{
		boundary(api.ProviderIdentity{Account: "PROD", Region: identity.Region}, "parent"),
		boundary(api.ProviderIdentity{Account: "TEST", Region: "AWS_US_WEST_2"}, "parent"),
		boundary(identity, "replaced"),
	} {
		value, err := ResolveDatabaseRef(bad, c, "orders", ref)
		require.ErrorIs(t, err, ErrReferenceNotReady)
		require.Empty(t, value)
	}
	good := boundary(identity, "parent")
	value, err := ResolveDatabaseRef(good, c, "orders", ref)
	require.NoError(t, err)
	require.Equal(t, `"PRODUCT"`, value)
	require.NoError(t, Revalidate(good, child))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pc), pc))
	pc.Status.CredentialVersion = "revision-b"
	require.NoError(t, c.Update(ctx, pc))
	require.ErrorIs(t, Revalidate(good, child), ErrReferenceNotReady)
	_, err = ResolveDatabaseRef(boundary(identity, "parent"), c, "orders", ref)
	require.ErrorIs(t, err, ErrReferenceNotReady)
	pc.Status.CredentialVersion = "revision-a"
	require.NoError(t, c.Update(ctx, pc))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(db), db))
	db.Spec.Paused = true
	require.NoError(t, c.Update(ctx, db))
	require.ErrorIs(t, Revalidate(good, child), ErrReferenceNotReady)
	_, err = ResolveDatabaseRef(good, c, "orders", ref)
	require.ErrorIs(t, err, ErrReferenceNotReady)
}

func TestSecretIsNeverDelegated(t *testing.T) {
	ctx := WithAllowedRefNamespaces(t.Context(), []string{"platform"})
	v, err := ResolveSecretKeyRef(ctx, nil, "orders", api.SecretKeyReference{Name: "credentials", Namespace: "platform", Key: "password"})
	require.ErrorIs(t, err, ErrRefNamespaceNotAllowed)
	require.Empty(t, v)
}
