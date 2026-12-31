package apiauthenticationintegrationwithauthorizationcodegrant

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// --------------------------------------------------------------------------
// Mock service
// --------------------------------------------------------------------------

type mockService struct {
	observeFn func(ctx context.Context, name snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error)
	createFn  func(ctx context.Context, opts snowflake.CreateAPIAuthenticationIntegrationOptions) error
	alterFn   func(ctx context.Context, opts snowflake.AlterAPIAuthenticationIntegrationOptions) error
	dropFn    func(ctx context.Context, name snowflake.AccountObjectIdentifier) error
}

func (m *mockService) Observe(ctx context.Context, name snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
	if m.observeFn != nil {
		return m.observeFn(ctx, name)
	}

	return &snowflake.APIAuthenticationIntegrationObservation{Exists: false}, nil
}

func (m *mockService) Create(ctx context.Context, opts snowflake.CreateAPIAuthenticationIntegrationOptions) error {
	if m.createFn != nil {
		return m.createFn(ctx, opts)
	}

	return nil
}

func (m *mockService) Alter(ctx context.Context, opts snowflake.AlterAPIAuthenticationIntegrationOptions) error {
	if m.alterFn != nil {
		return m.alterFn(ctx, opts)
	}

	return nil
}

func (m *mockService) Drop(ctx context.Context, name snowflake.AccountObjectIdentifier) error {
	if m.dropFn != nil {
		return m.dropFn(ctx, name)
	}

	return nil
}

// --------------------------------------------------------------------------
// Helpers
// --------------------------------------------------------------------------

func newTestIntegration(name, namespace string) *snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant {
	return &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  namespace,
			Generation: 1,
		},
		Spec: snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrantSpec{
			CommonSpec: snowplanev1alpha1.CommonSpec{
				DeletionPolicy: snowplanev1alpha1.DeletionPolicyDelete,
				ProviderRef:    snowplanev1alpha1.ProviderReference{Name: "default-pc"},
			},
			Name:          "MY_ACG_AUTH",
			Enabled:       testutil.Ptr(true),
			OAuthClientID: "acg-client",
			OAuthClientSecretRef: snowplanev1alpha1.SecretKeyReference{
				Name: "oauth-secret",
				Key:  "client-secret",
			},
		},
	}
}

func successfulObservation() *snowflake.APIAuthenticationIntegrationObservation {
	return &snowflake.APIAuthenticationIntegrationObservation{
		Exists: true,
		ShowOutput: &snowplanev1alpha1.SecurityIntegrationShowOutput{
			CreatedOn: "2024-01-01",
			Name:      "MY_ACG_AUTH",
			Type:      "API_AUTHENTICATION",
			Category:  "SECURITY",
			Enabled:   true,
		},
		DescribeOutput: map[string]string{
			"AUTH_TYPE":                    "OAUTH2",
			"OAUTH_CLIENT_ID":              "acg-client",
			"OAUTH_GRANT":                  "AUTHORIZATION_CODE",
			"OAUTH_TOKEN_ENDPOINT":         "",
			"OAUTH_AUTHORIZATION_ENDPOINT": "",
			"OAUTH_CLIENT_AUTH_METHOD":     "",
		},
	}
}

func newTestReconciler(mock *mockService, objs ...runtime.Object) *reconciler.GenericReconciler[*snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant, Service, *snowflake.APIAuthenticationIntegrationObservation] {
	scheme := testutil.TestScheme()

	cb := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{}, &snowplanev1alpha1.ProviderConfig{})
	for _, obj := range objs {
		cb = cb.WithRuntimeObjects(obj)
	}

	c := cb.Build()
	factory := testutil.NewTestClientFactory()
	rec := record.NewFakeRecorder(100)

	r := NewReconcilerWithServiceFactory(c, factory, rec, nil,
		func(_ context.Context, _ SnowflakeClient, _ string) (Service, func(context.Context), error) {
			return mock, nil, nil
		},
	)
	r.GVK = snowplanev1alpha1.GroupVersion.WithKind("APIAuthenticationIntegrationWithAuthorizationCodeGrant")

	return r
}

// --------------------------------------------------------------------------
// Tests: Standard reconcile behavioral suite
// --------------------------------------------------------------------------

func TestReconcile_StandardSuite(t *testing.T) {
	t.Parallel()

	testutil.ReconcileSuiteConfig{
		NewReconciler: func(objs ...runtime.Object) testutil.ReconcilerSetup {
			r := newTestReconciler(&mockService{}, objs...)
			return testutil.ReconcilerSetup{Reconciler: r, Client: r.Client}
		},
		NewFixture: func(name, ns string) client.Object {
			return newTestIntegration(name, ns)
		},
		NewBlankObject: func() client.Object {
			return &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{}
		},
		FinalizerName: finalizerName,
	}.Run(t)
}

// --------------------------------------------------------------------------
// Tests: Create flow
// --------------------------------------------------------------------------

func TestReconcile_Create(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}

	var capturedOpts snowflake.CreateAPIAuthenticationIntegrationOptions
	obs := successfulObservation()

	mock := &mockService{
		observeFn: func() func(ctx context.Context, name snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			call := 0
			return func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
				call++
				if call == 1 {
					return &snowflake.APIAuthenticationIntegrationObservation{Exists: false}, nil
				}

				return obs, nil
			}
		}(),
		createFn: func(_ context.Context, opts snowflake.CreateAPIAuthenticationIntegrationOptions) error {
			capturedOpts = opts
			return nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	result, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)
	assert.Equal(t, reconciler.DefaultRequeueInterval, result.RequeueAfter)

	assert.Equal(t, "MY_ACG_AUTH", capturedOpts.Name.Name())
	assert.Equal(t, snowflake.OAuthGrantTypeAuthorizationCode, capturedOpts.OAuthGrantType)
	assert.Equal(t, "acg-client", capturedOpts.OAuthClientID)
	assert.Equal(t, "acg-secret", capturedOpts.OAuthClientSecret)

	got := &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{}
	require.NoError(t, r.Client.Get(context.Background(), types.NamespacedName{Name: "myint", Namespace: "default"}, got))
	assert.True(t, conditions.IsTrue(got, snowplanev1alpha1.TypeReady))
}

func TestReconcile_CreateFails(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return &snowflake.APIAuthenticationIntegrationObservation{Exists: false}, nil
		},
		createFn: func(_ context.Context, _ snowflake.CreateAPIAuthenticationIntegrationOptions) error {
			return fmt.Errorf("permission denied")
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	_, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "permission denied")
}

func TestReconcile_CreateTerminalError(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return &snowflake.APIAuthenticationIntegrationObservation{Exists: false}, nil
		},
		createFn: func(_ context.Context, _ snowflake.CreateAPIAuthenticationIntegrationOptions) error {
			return snowflake.NewTerminalError(fmt.Errorf("invalid"))
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	_, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)
}

// --------------------------------------------------------------------------
// Tests: Update flow
// --------------------------------------------------------------------------

func TestReconcile_UpdateNoChanges(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Status.ObservedGeneration = 1

	obs := successfulObservation()

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return obs, nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	result, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)
	assert.Equal(t, reconciler.DefaultRequeueInterval, result.RequeueAfter)
}

func TestReconcile_UpdateCommentChanged(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Status.ObservedGeneration = 1
	obj.Generation = 2
	obj.Spec.Comment = testutil.Ptr("updated")

	obs := successfulObservation()
	obs.ShowOutput.Comment = "old"

	var capturedOpts snowflake.AlterAPIAuthenticationIntegrationOptions

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return obs, nil
		},
		alterFn: func(_ context.Context, opts snowflake.AlterAPIAuthenticationIntegrationOptions) error {
			capturedOpts = opts
			return nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	_, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)

	assert.NotNil(t, capturedOpts.Comment)
	assert.Equal(t, "updated", *capturedOpts.Comment)
}

func TestReconcile_AlterFails(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Status.ObservedGeneration = 1
	obj.Generation = 2
	obj.Spec.Comment = testutil.Ptr("change")

	obs := successfulObservation()
	obs.ShowOutput.Comment = "old"

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return obs, nil
		},
		alterFn: func(_ context.Context, _ snowflake.AlterAPIAuthenticationIntegrationOptions) error {
			return fmt.Errorf("alter failed")
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	_, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "alter failed")
}

// --------------------------------------------------------------------------
// Tests: Delete flow
// --------------------------------------------------------------------------

func TestReconcile_Delete(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	now := metav1.Now()
	obj.DeletionTimestamp = &now

	var dropCalled bool

	mock := &mockService{
		observeFn: func(context.Context, snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return &snowflake.APIAuthenticationIntegrationObservation{Exists: true}, nil
		}, dropFn: func(_ context.Context, name snowflake.AccountObjectIdentifier) error {
			dropCalled = true
			assert.Equal(t, "MY_ACG_AUTH", name.Name())
			return nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	result, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)
	assert.True(t, dropCalled)

	got := &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{}
	err = r.Client.Get(context.Background(), types.NamespacedName{Name: "myint", Namespace: "default"}, got)
	assert.True(t, apierrors.IsNotFound(err))
}

func TestReconcile_DeleteOrphanPolicy(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Spec.DeletionPolicy = snowplanev1alpha1.DeletionPolicyOrphan
	now := metav1.Now()
	obj.DeletionTimestamp = &now

	var dropCalled bool
	mock := &mockService{
		dropFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) error {
			dropCalled = true
			return nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	result, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)
	assert.False(t, dropCalled)
}

func TestReconcile_DeleteDropFails(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	now := metav1.Now()
	obj.DeletionTimestamp = &now

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return successfulObservation(), nil
		},
		dropFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) error {
			return fmt.Errorf("drop failed")
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	_, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "drop failed")
}

// --------------------------------------------------------------------------
// Tests: Immutable name
// --------------------------------------------------------------------------

func TestReconcile_ImmutableName(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}
	obj.Status.ObservedGeneration = 1
	obj.Spec.Name = "RENAMED_AUTH"
	obj.Status.ShowOutput = &snowplanev1alpha1.SecurityIntegrationShowOutput{
		Name: "MY_ACG_AUTH",
	}

	obs := successfulObservation()
	obs.ShowOutput.Name = "MY_ACG_AUTH"

	mock := &mockService{
		observeFn: func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			return obs, nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))

	testutil.BindManaged(t, r.Client, obj, r.Adapter)
	result, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)

	got := &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{}
	require.NoError(t, r.Client.Get(context.Background(), types.NamespacedName{Name: "myint", Namespace: "default"}, got))
	assert.False(t, conditions.IsTrue(got, snowplanev1alpha1.TypeReady))
}

// --------------------------------------------------------------------------
// Tests: Unit tests for helpers
// --------------------------------------------------------------------------

func newOAuthSecret(namespace string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "oauth-secret",
			Namespace: namespace,
		},
		Data: map[string][]byte{
			"client-secret": []byte("acg-secret"),
		},
	}
}

func TestBuildCreateOptions(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")

	scheme := testutil.TestScheme()
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(newOAuthSecret("default")).Build()

	opts, err := buildCreateOptions(context.Background(), c, obj, id)
	require.NoError(t, err)
	assert.Equal(t, "MY_ACG_AUTH", opts.Name.Name())
	assert.Equal(t, snowflake.OAuthGrantTypeAuthorizationCode, opts.OAuthGrantType)
	assert.Equal(t, "acg-client", opts.OAuthClientID)
	assert.Equal(t, "acg-secret", opts.OAuthClientSecret)
	assert.NotNil(t, opts.Enabled)
	assert.True(t, *opts.Enabled)
}

func TestApplyObservation(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obs := successfulObservation()

	applyObservation(obj, obs)

	assert.Equal(t, "MY_ACG_AUTH", obj.Status.FullyQualifiedName)
	assert.NotNil(t, obj.Status.ShowOutput)
	assert.Equal(t, "MY_ACG_AUTH", obj.Status.ShowOutput.Name)
	assert.NotNil(t, obj.Status.DescribeOutput)
	assert.Equal(t, "OAUTH2", *obj.Status.DescribeOutput.AuthType)
}

func TestDetectDrift_NoDrift(t *testing.T) {
	t.Parallel()

	obj := &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{
		Spec: snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrantSpec{
			Name:    "MY_ACG_AUTH",
			Enabled: testutil.Ptr(true),
		},
	}

	obs := &snowflake.APIAuthenticationIntegrationObservation{
		ShowOutput: &snowplanev1alpha1.SecurityIntegrationShowOutput{
			Name:    "MY_ACG_AUTH",
			Enabled: true,
		},
	}

	result := detectDrift(obj, obs)
	assert.False(t, result.HasDrift)
}

func TestDetectDrift_WithDrift(t *testing.T) {
	t.Parallel()

	obj := &snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{
		Spec: snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrantSpec{
			Name:    "MY_ACG_AUTH",
			Enabled: testutil.Ptr(true),
			Comment: testutil.Ptr("desired"),
		},
	}

	obs := &snowflake.APIAuthenticationIntegrationObservation{
		ShowOutput: &snowplanev1alpha1.SecurityIntegrationShowOutput{
			Name:    "MY_ACG_AUTH",
			Enabled: true,
			Comment: "drifted",
		},
	}

	result := detectDrift(obj, obs)
	assert.True(t, result.HasDrift)
	assert.Contains(t, result.Summary(), "COMMENT")
}

// --------------------------------------------------------------------------
// Tests: buildAlterOptions diff-checking
// --------------------------------------------------------------------------

func TestBuildAlterOptions(t *testing.T) {
	t.Parallel()

	t.Run("TokenEndpointSkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthTokenEndpoint = testutil.Ptr("https://token.example.com")
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_TOKEN_ENDPOINT"] = "https://token.example.com"

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.OAuthTokenEndpoint, "OAuthTokenEndpoint should be nil when unchanged")
	})

	t.Run("TokenEndpointSentWhenChanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthTokenEndpoint = testutil.Ptr("https://new-token.example.com")
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_TOKEN_ENDPOINT"] = "https://old-token.example.com"

		opts := buildAlterOptions(obj, id, obs)
		require.NotNil(t, opts.OAuthTokenEndpoint)
		assert.Equal(t, "https://new-token.example.com", *opts.OAuthTokenEndpoint)
	})

	t.Run("AuthorizationEndpointSkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthAuthorizationEndpoint = testutil.Ptr("https://auth.example.com")
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_AUTHORIZATION_ENDPOINT"] = "https://auth.example.com"

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.OAuthAuthorizationEndpoint, "OAuthAuthorizationEndpoint should be nil when unchanged")
	})

	t.Run("AuthorizationEndpointSentWhenChanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthAuthorizationEndpoint = testutil.Ptr("https://new-auth.example.com")
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_AUTHORIZATION_ENDPOINT"] = "https://old-auth.example.com"

		opts := buildAlterOptions(obj, id, obs)
		require.NotNil(t, opts.OAuthAuthorizationEndpoint)
		assert.Equal(t, "https://new-auth.example.com", *opts.OAuthAuthorizationEndpoint)
	})

	t.Run("ClientAuthMethodSkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		method := snowplanev1alpha1.OAuthClientAuthMethodPost
		obj.Spec.OAuthClientAuthMethod = &method
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_CLIENT_AUTH_METHOD"] = "CLIENT_SECRET_POST"

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.OAuthClientAuthMethod, "OAuthClientAuthMethod should be nil when unchanged")
	})

	t.Run("AllFieldsSentWhenNoDescribeOutput", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthTokenEndpoint = testutil.Ptr("https://token.example.com")
		obj.Spec.OAuthAuthorizationEndpoint = testutil.Ptr("https://auth.example.com")
		method := snowplanev1alpha1.OAuthClientAuthMethodPost
		obj.Spec.OAuthClientAuthMethod = &method
		obj.Spec.OAuthAccessTokenValidity = testutil.Ptr(3600)
		obj.Spec.OAuthRefreshTokenValidity = testutil.Ptr(86400)
		obj.Spec.OAuthAllowedScopes = []string{"scope1"}
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := &snowflake.APIAuthenticationIntegrationObservation{
			Exists:     true,
			ShowOutput: successfulObservation().ShowOutput,
		}

		opts := buildAlterOptions(obj, id, obs)
		assert.NotNil(t, opts.OAuthTokenEndpoint, "Should send when no DESCRIBE output")
		assert.NotNil(t, opts.OAuthAuthorizationEndpoint, "Should send when no DESCRIBE output")
		assert.NotNil(t, opts.OAuthClientAuthMethod, "Should send when no DESCRIBE output")
		assert.NotNil(t, opts.OAuthAccessTokenValidity, "Should send when no DESCRIBE output")
		assert.NotNil(t, opts.OAuthRefreshTokenValidity, "Should send when no DESCRIBE output")
		assert.NotNil(t, opts.OAuthAllowedScopes, "Should send when no DESCRIBE output")
	})

	t.Run("AccessTokenValiditySkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthAccessTokenValidity = testutil.Ptr(3600)
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_ACCESS_TOKEN_VALIDITY"] = "3600"

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.OAuthAccessTokenValidity, "Should skip when value matches DESCRIBE output")
	})

	t.Run("RefreshTokenValiditySkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthRefreshTokenValidity = testutil.Ptr(86400)
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_REFRESH_TOKEN_VALIDITY"] = "86400"

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.OAuthRefreshTokenValidity, "Should skip when value matches DESCRIBE output")
	})

	t.Run("RefreshTokenValiditySentWhenChanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthRefreshTokenValidity = testutil.Ptr(172800)
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_REFRESH_TOKEN_VALIDITY"] = "86400"

		opts := buildAlterOptions(obj, id, obs)
		require.NotNil(t, opts.OAuthRefreshTokenValidity)
		assert.Equal(t, int32(172800), *opts.OAuthRefreshTokenValidity)
	})

	t.Run("AllowedScopesSkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()

		obj := newTestIntegration("myint", "default")
		obj.Spec.OAuthAllowedScopes = []string{"scope1", "scope2"}
		id := snowflake.NewAccountObjectIdentifier("MY_ACG_AUTH")
		obs := successfulObservation()
		obs.DescribeOutput["OAUTH_ALLOWED_SCOPES"] = "scope1,scope2"

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.OAuthAllowedScopes, "Should skip when scopes match DESCRIBE output")
	})
}

// --------------------------------------------------------------------------
// Tests: Event emission
// --------------------------------------------------------------------------

func TestReconcile_EventEmission_Create(t *testing.T) {
	t.Parallel()

	obj := newTestIntegration("myint", "default")
	obj.Finalizers = []string{finalizerName}

	obs := successfulObservation()

	mock := &mockService{
		observeFn: func() func(ctx context.Context, name snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
			call := 0
			return func(_ context.Context, _ snowflake.AccountObjectIdentifier) (*snowflake.APIAuthenticationIntegrationObservation, error) {
				call++
				if call == 1 {
					return &snowflake.APIAuthenticationIntegrationObservation{Exists: false}, nil
				}

				return obs, nil
			}
		}(),
		createFn: func(_ context.Context, _ snowflake.CreateAPIAuthenticationIntegrationOptions) error {
			return nil
		},
	}

	r := newTestReconciler(mock, obj, testutil.NewTestPC("default"), testutil.NewTestSecret("default"), newOAuthSecret("default"))
	rec := r.Recorder.(*record.FakeRecorder)

	_, err := r.Reconcile(context.Background(), testutil.ReconcileReq("myint", "default"))
	require.NoError(t, err)

	events := testutil.DrainEvents(rec)
	require.Len(t, events, 1)
	assert.Contains(t, events[0], "Normal")
	assert.Contains(t, events[0], "Creating")
}
