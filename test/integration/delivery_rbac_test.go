//go:build integration

package integration

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admissionregistration/v1"
	auth "k8s.io/api/authorization/v1"

	rbac "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

// Exercise the actual example Roles against the API server's authorizer.
// Neither an author nor a delivery service should inherit the other's grants.
func TestDeliveryPermissions(t *testing.T) {
	const reviewer = "system:serviceaccount:delivery:review"
	const local = "system:serviceaccount:delivery:local"
	const author = "system:serviceaccount:orders:author"
	for _, ns := range []string{"orders", "platform", "orders-test"} {
		ensureTestNamespace(t, ns)
	}
	for _, file := range []string{"orders-example.yaml", "local-review-example.yaml"} {
		input, err := os.Open("../../config/rbac/" + file)
		require.NoError(t, err)
		decoder := yaml.NewYAMLOrJSONDecoder(input, 4096)
		for {
			var role rbac.Role
			err := decoder.Decode(&role)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err)
			require.NoError(t, k8sClient.Create(ctx, &role))
			principal := reviewer
			switch role.Name {
			case "orders-local-review":
				principal = local
			case "orders-schema-author":
				principal = author
			}
			binding := &rbac.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: role.Name, Namespace: role.Namespace},
				Subjects:   []rbac.Subject{{Kind: "User", APIGroup: rbac.GroupName, Name: principal}},
				RoleRef:    rbac.RoleRef{Kind: "Role", APIGroup: rbac.GroupName, Name: role.Name},
			}
			require.NoError(t, k8sClient.Create(ctx, binding))
		}
		require.NoError(t, input.Close())
	}
	allowed := func(user, ns, verb, resource, name string) bool {
		group := api.GroupVersion.Group
		switch resource {
		case "secrets":
			group = ""
		case "jobs":
			group = "batch"
		}
		review := &auth.SubjectAccessReview{Spec: auth.SubjectAccessReviewSpec{User: user, ResourceAttributes: &auth.ResourceAttributes{Group: group, Namespace: ns, Verb: verb, Resource: resource, Name: name}}}
		require.NoError(t, k8sClient.Create(ctx, review))
		require.Empty(t, review.Status.EvaluationError)
		return review.Status.Allowed
	}
	require.Eventually(t, func() bool {
		return allowed(author, "orders", "patch", "schemas", "orders") &&
			allowed(reviewer, "orders", "get", "schemas", "orders") &&
			allowed(reviewer, "platform", "get", "providerconfigs", "orders") &&
			allowed(local, "orders-test", "get", "providerconfigs", "orders-local") &&
			allowed(local, "orders-test", "get", "schemas", "orders")
	}, defaultTimeout, defaultInterval)
	for _, user := range []string{author, reviewer, local} {
		for _, ns := range []string{"orders", "platform", "orders-test"} {
			for range 2 {
				require.False(t, allowed(user, ns, "get", "secrets", "credentials"))
				require.False(t, allowed(user, ns, "create", "jobs", ""))
				require.False(t, allowed(user, ns, "patch", "providerconfigs", "orders"))
				require.False(t, allowed(user, ns, "list", "schemas", ""))
				require.False(t, allowed(user, ns, "get", "schemas", "other"))
				if user != author {
					require.False(t, allowed(user, ns, "patch", "schemas", "orders"))
				}
			}
		}
	}
	require.False(t, allowed(author, "platform", "get", "providerconfigs", "orders"))
	require.False(t, allowed(local, "orders", "get", "schemas", "orders"))
	require.False(t, allowed(reviewer, "orders-test", "get", "schemas", "orders"))
	t.Run("author field policy", func(t *testing.T) { exerciseAuthorPolicy(t, author) })
}

func installAdmissionExample(t *testing.T, name string) {
	input, err := os.Open("../../config/admission/" + name + ".yaml")
	require.NoError(t, err)
	defer input.Close()
	decoder := yaml.NewYAMLOrJSONDecoder(input, 4096)
	var policy admission.ValidatingAdmissionPolicy
	var binding admission.ValidatingAdmissionPolicyBinding
	require.NoError(t, decoder.Decode(&policy))
	require.NoError(t, decoder.Decode(&binding))
	for _, obj := range []client.Object{&policy, &binding} {
		require.NoError(t, k8sClient.Create(ctx, obj, client.FieldValidation(metav1.FieldValidationStrict)))
		t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, obj)) })
	}
}

func exerciseAuthorPolicy(t *testing.T, username string) {
	installAdmissionExample(t, "orders-schema-author")
	obj := newTestSchema("orders", "ORDERS", "product")
	obj.Namespace = "orders"
	obj.Spec.DatabaseRef.Namespace = "platform"
	obj.Spec.ProviderRef = api.ProviderReference{Namespace: "platform", Name: "orders"}
	obj.Spec.Paused = true
	require.NoError(t, k8sClient.Create(ctx, obj))
	t.Cleanup(func() { require.NoError(t, k8sClient.Delete(ctx, obj)) })
	cfg := rest.CopyConfig(testEnv.Config)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: username}
	author, err := client.New(cfg, client.Options{Scheme: k8sClient.Scheme()})
	require.NoError(t, err)
	check := func(body string) error {
		return author.Patch(ctx, obj.DeepCopy(), client.RawPatch(types.MergePatchType, []byte(body)), client.DryRunAll)
	}
	require.Eventually(t, func() bool {
		err := check(`{"spec":{"paused":false}}`)
		return err != nil && strings.Contains(err.Error(), "Only spec.comment")
	}, defaultTimeout, defaultInterval)
	require.NoError(t, check(`{"spec":{"comment":"Reviewed"}}`))
	for _, patch := range []string{
		`{"spec":{"paused":null}}`,
		`{"spec":{"managedAccess":true}}`,
		`{"spec":{"managementPolicies":{"observeOnly":true}}}`,
		`{"metadata":{"annotations":{"snowplane.hupe1980.github.io/force-new":"true"}}}`,
		`{"metadata":{"finalizers":["example.org/hold"]}}`,
	} {
		require.ErrorContains(t, check(patch), "orders-schema-author", patch)
	}
}
