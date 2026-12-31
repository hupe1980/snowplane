package snowplane_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const apiGroup = "snowplane.hupe1980.github.io"

// Use the generated names. Pluralizing Go types disagrees with controller-gen
// for names such as StorageIntegrationAWS.
func registeredCRDPlurals(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "config", "crd", "bases", apiGroup+"_*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	plurals := make([]string, 0, len(files))
	for _, path := range files {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		var crd struct {
			Spec struct {
				Names struct{ Plural string }
			}
		}
		require.NoError(t, yaml.Unmarshal(raw, &crd))
		require.NotEmpty(t, crd.Spec.Names.Plural, path)
		plurals = append(plurals, crd.Spec.Names.Plural)
	}
	return plurals
}

func helmClusterRoles(t *testing.T, flags ...string) map[string]rbacv1.ClusterRole {
	t.Helper()
	manifests := helmTemplateShow(t, "rbac.yaml", flags...)
	decode := yaml.NewYAMLOrJSONDecoder(strings.NewReader(manifests), 4096)
	roles := make(map[string]rbacv1.ClusterRole)
	for {
		var role rbacv1.ClusterRole
		err := decode.Decode(&role)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if role.Kind == "ClusterRole" {
			require.NotContains(t, roles, role.Name)
			roles[role.Name] = role
		}
	}
	require.Len(t, roles, 3)
	return roles
}

func permissions(role rbacv1.ClusterRole, group string) map[string][]string {
	verbs := make(map[string][]string)
	for _, rule := range role.Rules {
		for _, g := range rule.APIGroups {
			if g == group || g == "*" {
				for _, resource := range rule.Resources {
					verbs[resource] = append(verbs[resource], rule.Verbs...)
				}
			}
		}
	}
	return verbs
}

func TestRBAC(t *testing.T) {
	plurals := registeredCRDPlurals(t)
	helm := helmClusterRoles(t)
	for _, tc := range []struct {
		name, file string
	}{
		{"snowplane", "role.yaml"},
		{"snowplane-editor", "role_editor.yaml"},
		{"snowplane-viewer", "role_viewer.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", tc.file))
			require.NoError(t, err)
			var standalone rbacv1.ClusterRole
			require.NoError(t, yaml.UnmarshalStrict(raw, &standalone))
			require.Contains(t, helm, tc.name)
			read := []string{"get", "list", "watch"}
			edit := []string{"get", "list", "watch", "create", "update", "patch", "delete"}
			want := map[string][]string{}
			for _, resource := range plurals {
				want[resource] = read
				want[resource+"/status"] = []string{"get"}
				switch tc.name {
				case "snowplane":
					want[resource] = edit
					want[resource+"/status"] = []string{"get", "patch", "update"}
					want[resource+"/finalizers"] = []string{"update"}
				case "snowplane-editor":
					switch resource {
					case "sqlstatements", "providerconfigs", "fieldexports":
						// These need a separate explicit grant.
					default:
						want[resource] = edit
					}
				}
			}
			for source, role := range map[string]rbacv1.ClusterRole{"helm": helm[tc.name], "standalone": standalone} {
				t.Run(source, func(t *testing.T) {
					for label := range role.Labels {
						assert.NotContains(t, label, "rbac.authorization.k8s.io/aggregate-to-")
					}
					actual := permissions(role, apiGroup)
					assert.Len(t, actual, len(want))
					for name, verbs := range want {
						assert.ElementsMatch(t, verbs, actual[name], name)
					}
					core := permissions(role, "")
					if tc.name == "snowplane" {
						assert.Empty(t, permissions(role, "coordination.k8s.io"), "leader election must be namespaced")
						for _, name := range []string{"secrets", "configmaps", "namespaces"} {
							assert.ElementsMatch(t, read, core[name], name)
						}
					} else {
						assert.Empty(t, core)
					}
				})
			}
		})
	}
}

func TestSecretAndConfigMapRBAC(t *testing.T) {
	const disable = "rbac.secrets.read=false"
	core := permissions(helmClusterRoles(t, disable)["snowplane"], "")
	assert.NotContains(t, core, "secrets")
	assert.Contains(t, helmTemplateShow(t, "deployment.yaml", disable), "--watch-secrets=false")

	core = permissions(helmClusterRoles(t, "rbac.secrets.write=true", "rbac.configMaps.write=true")["snowplane"], "")
	for _, name := range []string{"secrets", "configmaps"} {
		assert.ElementsMatch(t, []string{"get", "list", "watch", "create", "patch", "delete"}, core[name], name)
	}
}
