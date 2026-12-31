package snowplane_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// helmTemplateShow renders a single Helm template file and returns the YAML output.
func helmTemplateShow(t *testing.T, templateFile string, setFlags ...string) string {
	t.Helper()

	args := make([]string, 0, 5+2*len(setFlags))
	args = append(args,
		"template", "snowplane", ".",
		"--show-only", "templates/"+templateFile,
	)

	for _, f := range setFlags {
		args = append(args, "--set", f)
	}

	cmd := exec.Command("helm", args...)

	out, err := cmd.CombinedOutput()
	output := string(out)

	if err != nil && strings.Contains(output, "could not find template") {
		return ""
	}

	require.NoError(t, err, "helm template failed: %s", output)

	return output
}

// --------------------------------------------------------------------------
// Deployment tests
// --------------------------------------------------------------------------

func TestDeployment_DefaultArgs(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml")
	require.Contains(t, out, "kind: Deployment")

	// Controller flags with defaults
	assert.Contains(t, out, "--max-concurrent-reconciles=3")
	assert.Contains(t, out, "--requeue-interval=5m")
	assert.Contains(t, out, "--snowflake-op-timeout=60s")
	assert.Contains(t, out, "--rate-limit-qps=10")
	assert.Contains(t, out, "--rate-limit-burst=20")
	assert.Contains(t, out, "--account-rate-limit-qps=50")
	assert.Contains(t, out, "--account-rate-limit-burst=100")
	assert.Contains(t, out, "--circuit-breaker-threshold=5")
	assert.Contains(t, out, "--circuit-breaker-reset-timeout=60s")
	assert.Contains(t, out, "--zap-log-level=info")
}

func TestDeployment_CustomControllerFlags(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml",
		"controller.maxConcurrentReconciles=10",
		"controller.requeueInterval=10m",
		"controller.snowflakeOpTimeout=120s",
		"controller.allowedRoles=SYSADMIN\\,DBA",
		"controller.disableControllers=internalstage\\,view",
	)
	assert.Contains(t, out, "--max-concurrent-reconciles=10")
	assert.Contains(t, out, "--requeue-interval=10m")
	assert.Contains(t, out, "--snowflake-op-timeout=120s")
	assert.Contains(t, out, "--allowed-roles=SYSADMIN,DBA")
	assert.Contains(t, out, "--disable-controllers=internalstage,view")
}

func TestDeployment_RateLimitFlags(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml",
		"rateLimit.qps=25",
		"rateLimit.burst=50",
		"rateLimit.accountQps=100",
		"rateLimit.accountBurst=200",
	)
	assert.Contains(t, out, "--rate-limit-qps=25")
	assert.Contains(t, out, "--rate-limit-burst=50")
	assert.Contains(t, out, "--account-rate-limit-qps=100")
	assert.Contains(t, out, "--account-rate-limit-burst=200")
}

func TestDeployment_LeaderElectionEnabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml")
	assert.Contains(t, out, "--leader-elect")
	assert.Contains(t, out, "--leader-election-id=")
}

func TestDeployment_LeaderElectionDisabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "leaderElection.enabled=false")
	assert.NotContains(t, out, "--leader-elect")
}

func TestDeployment_AlphaResourcesDisabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "controller.enableAlphaResources=false")
	assert.Contains(t, out, "--enable-alpha-resources=false")
}

func TestDeployment_DevelopmentLogging(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "logging.development=true")
	assert.Contains(t, out, "--development")

	outDefault := helmTemplateShow(t, "deployment.yaml")
	assert.NotContains(t, outDefault, "--development")
}

func TestDeployment_WatchNamespaces(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "watchNamespaces=default\\,team-a")
	assert.Contains(t, out, "--watch-namespaces=default,team-a")

	outDefault := helmTemplateShow(t, "deployment.yaml")
	assert.NotContains(t, outDefault, "--watch-namespaces")
}

func TestDeployment_Ports(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml")
	assert.Contains(t, out, "containerPort: 8080")
	assert.Contains(t, out, "containerPort: 8081")
	assert.Contains(t, out, "name: metrics")
	assert.Contains(t, out, "name: health")
}

func TestDeployment_CustomPorts(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml",
		"metrics.containerPort=9090",
		"healthProbes.containerPort=9091",
	)
	assert.Contains(t, out, "containerPort: 9090")
	assert.Contains(t, out, "containerPort: 9091")
}

func TestDeployment_HealthProbes(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml")
	assert.Contains(t, out, "/healthz")
	assert.Contains(t, out, "/readyz")
	assert.Contains(t, out, "livenessProbe:")
	assert.Contains(t, out, "readinessProbe:")
	assert.Contains(t, out, "startupProbe:")
}

func TestDeployment_SecurityContext(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml")
	assert.Contains(t, out, "runAsNonRoot: true")
	assert.Contains(t, out, "readOnlyRootFilesystem: true")
	assert.Contains(t, out, "allowPrivilegeEscalation: false")
}

func TestDeployment_Replicas(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "replicaCount=3")
	assert.Contains(t, out, "replicas: 3")
}

func TestDeployment_PriorityClassName(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "priorityClassName=system-cluster-critical")
	assert.Contains(t, out, "priorityClassName:")
	assert.Contains(t, out, "system-cluster-critical")
}

func TestDeployment_WorkloadIdentity(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "deployment.yaml", "workloadIdentity.enabled=true", "workloadIdentity.audience=example")
	assert.Contains(t, out, "snowflake-token")
	assert.Contains(t, out, "serviceAccountToken")
	assert.Contains(t, out, "volumeMounts:")
	assert.Contains(t, out, "volumes:")

	outDefault := helmTemplateShow(t, "deployment.yaml")
	assert.NotContains(t, outDefault, "snowflake-token")
}

// --------------------------------------------------------------------------
// ServiceAccount tests
// --------------------------------------------------------------------------

func TestServiceAccount_CreatedByDefault(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "serviceaccount.yaml")
	require.NotEmpty(t, out)
	assert.Contains(t, out, "kind: ServiceAccount")
}

func TestServiceAccount_Disabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "serviceaccount.yaml", "serviceAccount.create=false")
	assert.Empty(t, out)
}

func TestServiceAccount_CustomAnnotations(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "serviceaccount.yaml",
		"serviceAccount.annotations.eks\\.amazonaws\\.com/role-arn=arn:aws:iam::123:role/test",
	)
	assert.Contains(t, out, "eks.amazonaws.com/role-arn")
}

// --------------------------------------------------------------------------
// Service (metrics) tests
// --------------------------------------------------------------------------

func TestServiceMetrics_EnabledByDefault(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "service-metrics.yaml")
	require.NotEmpty(t, out)
	assert.Contains(t, out, "kind: Service")
	assert.Contains(t, out, "port: 8080")
	assert.Contains(t, out, "component: metrics")
}

func TestServiceMetrics_Disabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "service-metrics.yaml", "metrics.service.enabled=false")
	assert.Empty(t, out)
}

func TestServiceMetrics_CustomPort(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "service-metrics.yaml", "metrics.service.port=9090")
	assert.Contains(t, out, "port: 9090")
}

// --------------------------------------------------------------------------
// PodDisruptionBudget tests
// --------------------------------------------------------------------------

func TestPDB_EnabledByDefault(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "pdb.yaml")
	require.NotEmpty(t, out)
	assert.Contains(t, out, "kind: PodDisruptionBudget")
	assert.Contains(t, out, "maxUnavailable: 1")
}

func TestPDB_Disabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "pdb.yaml", "podDisruptionBudget.enabled=false")
	assert.Empty(t, out)
}

// --------------------------------------------------------------------------
// ServiceMonitor tests
// --------------------------------------------------------------------------

func TestServiceMonitor_DisabledByDefault(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "servicemonitor.yaml")
	assert.Empty(t, out)
}

func TestServiceMonitor_Enabled(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "servicemonitor.yaml", "metrics.serviceMonitor.enabled=true")
	require.NotEmpty(t, out)
	assert.Contains(t, out, "kind: ServiceMonitor")
	assert.Contains(t, out, "interval: 30s")
	assert.Contains(t, out, "path: /metrics")
}

func TestServiceMonitor_CustomInterval(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "servicemonitor.yaml",
		"metrics.serviceMonitor.enabled=true",
		"metrics.serviceMonitor.interval=60s",
	)
	assert.Contains(t, out, "interval: 60s")
}

func TestServiceMonitor_AdditionalLabels(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "servicemonitor.yaml",
		"metrics.serviceMonitor.enabled=true",
		"metrics.serviceMonitor.additionalLabels.release=prometheus",
	)
	assert.Contains(t, out, "release: prometheus")
}

// --------------------------------------------------------------------------
// Grafana dashboard tests
// --------------------------------------------------------------------------

func TestGrafanaDashboard_DisabledByDefault(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "grafana-dashboard.yaml")
	assert.Empty(t, out, "grafana dashboard should not render when disabled (default)")
}

func TestGrafanaDashboard_EnabledRendersConfigMap(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "grafana-dashboard.yaml",
		"grafana.dashboard.enabled=true",
	)
	assert.Contains(t, out, "kind: ConfigMap")
	assert.Contains(t, out, "grafana-dashboard")
	assert.Contains(t, out, "grafana_dashboard: \"1\"")
	assert.Contains(t, out, "snowplane-dashboard.json")
}

func TestGrafanaDashboard_CustomNamespace(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "grafana-dashboard.yaml",
		"grafana.dashboard.enabled=true",
		"grafana.dashboard.namespace=monitoring",
	)
	assert.Contains(t, out, "namespace: monitoring")
}

func TestGrafanaDashboard_CustomLabels(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "grafana-dashboard.yaml",
		"grafana.dashboard.enabled=true",
		"grafana.dashboard.labels.team=platform",
	)
	assert.Contains(t, out, "team: platform")
}

func TestGrafanaDashboard_CustomAnnotations(t *testing.T) {
	t.Parallel()

	out := helmTemplateShow(t, "grafana-dashboard.yaml",
		"grafana.dashboard.enabled=true",
		"grafana.dashboard.annotations.source=snowplane",
	)
	assert.Contains(t, out, "source: snowplane")
}

func TestMetricsDisabled(t *testing.T) {
	settings := []string{"metrics.enabled=false", "metrics.serviceMonitor.enabled=true", "metrics.prometheusRule.enabled=true"}
	deployment := helmTemplateShow(t, "deployment.yaml", settings...)
	assert.Contains(t, deployment, "--metrics-bind-address=0")
	assert.NotContains(t, deployment, "name: metrics")
	assert.NotContains(t, helmTemplateShow(t, "networkpolicy.yaml", settings...), "port: 8080")
	for _, file := range []string{"service-metrics.yaml", "servicemonitor.yaml", "prometheusrule.yaml"} {
		assert.Empty(t, helmTemplateShow(t, file, settings...), file)
	}
}

func TestDeploymentOverrides(t *testing.T) {
	deployment := helmTemplateShow(t, "deployment.yaml", "metrics.containerPort=9090", "healthProbes.containerPort=9091",
		"controller.enableSQLStatement=true", "controller.sqlStatementDenylist=DROP USER")
	assert.Contains(t, deployment, "--metrics-bind-address=:9090")
	assert.Contains(t, deployment, "--health-probe-bind-address=:9091")
	assert.Contains(t, deployment, "--enable-sql-statement")
	assert.Contains(t, deployment, "--sql-statement-denylist=DROP USER")

	pdb := helmTemplateShow(t, "pdb.yaml", "podDisruptionBudget.minAvailable=1")
	assert.Contains(t, pdb, "minAvailable: 1")
	assert.NotContains(t, pdb, "maxUnavailable:")
}

func TestWebhook(t *testing.T) {
	for _, settings := range [][]string{
		{"webhook.enabled=true"},
		{"webhook.enabled=true", "webhook.certManager.enabled=false", "webhook.caBundle=Y2E="},
	} {
		out := helmTemplateShow(t, "webhook-validating.yaml", settings...)
		var conf admissionv1.ValidatingWebhookConfiguration
		require.NoError(t, yaml.UnmarshalStrict([]byte(out), &conf))
		require.Len(t, conf.Webhooks, 1)
		service := conf.Webhooks[0].ClientConfig.Service
		require.NotNil(t, service)
		require.NotNil(t, service.Path)
		assert.Equal(t, "/validate-ownership", *service.Path)
		if len(settings) == 1 {
			assert.NotEmpty(t, conf.Annotations["cert-manager.io/inject-ca-from"])
		} else {
			assert.Equal(t, []byte("ca"), conf.Webhooks[0].ClientConfig.CABundle)
		}
	}
	cert := helmTemplateShow(t, "webhook-certificate.yaml", "webhook.enabled=true",
		"webhook.certManager.issuerRef.name=internal-ca", "webhook.certManager.issuerRef.kind=ClusterIssuer")
	assert.NotContains(t, cert, "kind: Issuer")
	assert.Contains(t, cert, "kind: ClusterIssuer")
	assert.Contains(t, cert, "name: internal-ca")
}

func TestInvalidCombinations(t *testing.T) {
	for _, tc := range []struct {
		values, message string
	}{
		{"replicaCount=2,leaderElection.enabled=false", "leaderElection.enabled is required for multiple replicas"},
		{"workloadIdentity.enabled=true", "workloadIdentity.audience is required"},
		{"rbac.secrets.read=false,rbac.secrets.write=true", "rbac.secrets.write requires rbac.secrets.read"},
		{"sharding.enabled=true,sharding.shardID=2,sharding.shardCount=2", "sharding.shardID must be less than sharding.shardCount"},
	} {
		out, err := exec.Command("helm", "template", "snowplane", ".", "--set", tc.values).CombinedOutput()
		require.Error(t, err)
		assert.Contains(t, string(out), tc.message)
	}
}
