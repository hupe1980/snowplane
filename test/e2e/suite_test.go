//go:build e2e

// Package e2e contains end-to-end tests that deploy the Snowplane operator
// into a k3s testcontainer and test against a real Snowflake account.
//
// Prerequisites:
//
//	docker, helm (for chart deployment)
//	Dedicated sandbox scope, role and cleanup ledger as checked by preflight.Open
//	go test -tags e2e -v -timeout 15m -count=1 ./test/e2e/
package e2e

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/snowflakedb/gosnowflake/v2"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go/modules/k3s"

	"github.com/hupe1980/snowplane/internal/clients/snowflake/sqlbuilder"
	"github.com/hupe1980/snowplane/test/e2e/preflight"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	defaultTimeout  = 3 * time.Minute
	defaultInterval = 2 * time.Second
	testNamespace   = "snowplane-system"
	providerName    = "default"

	// k3s image to use for the testcontainer.
	k3sImage = "rancher/k3s:v1.31.6-k3s1"
	// Docker image name for the operator built during setup.
	operatorImage = "snowplane:e2e"
)

var (
	liveRun       *preflight.Run
	sequence      atomic.Uint64
	k8sClient     kubernetes.Interface
	dynamicClient dynamic.Interface
	sfDB          *sql.DB

	sfAccount    string
	sfUser       string
	sfPassword   string
	sfPrivateKey string
	sfRole       string
	sfWarehouse  string
)

var (
	gvrDatabase = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "databases",
	}
	gvrSchema = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "schemas",
	}
	gvrWarehouse = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "warehouses",
	}
	gvrUser = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "users",
	}
	gvrAccountRole = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "accountroles",
	}
	gvrDatabaseRole = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "databaseroles",
	}
	gvrTable = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "tables",
	}
	gvrView = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "views",
	}
	gvrFieldExport = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "fieldexports",
	}
	gvrGrantPrivilegesToAccountRole = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "grantprivilegestoaccountroles",
	}
	gvrGrantPrivilegesToDatabaseRole = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "grantprivilegestodatabaseroles",
	}
	gvrNetworkPolicy = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "networkpolicies",
	}
	gvrMaskingPolicy = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "maskingpolicies",
	}
	gvrPasswordPolicy = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "passwordpolicies",
	}
	gvrTask = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "tasks",
	}
	gvrStreamOnTable = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "streamontables",
	}
	gvrAPIIntegration = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "apiintegrations",
	}
	gvrProviderConfig = schema.GroupVersionResource{
		Group: "snowplane.hupe1980.github.io", Version: "v1alpha1", Resource: "providerconfigs",
	}
)

func TestMain(m *testing.M) {
	flag.Parse()
	// Listing the suite and the standard compile-only selection are offline.
	if flag.Lookup("test.list").Value.String() != "" || flag.Lookup("test.run").Value.String() == "^$" {
		os.Exit(m.Run())
	}
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) (exitCode int) {
	run, err := preflight.Open(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	liveRun = run
	defer func() {
		if err := run.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "unable to close cleanup ledger")
			exitCode = 1
		}
	}()
	sfAccount, sfUser, sfRole = run.Account, run.User, run.Role
	sfPassword = os.Getenv("SNOWFLAKE_PASSWORD")
	sfPrivateKey = os.Getenv("SNOWFLAKE_PRIVATE_KEY")
	sfWarehouse = os.Getenv("SNOWFLAKE_WAREHOUSE")
	// Do not forward authentication material to helper subprocesses.
	_ = os.Unsetenv("SNOWFLAKE_PASSWORD")
	_ = os.Unsetenv("SNOWFLAKE_PRIVATE_KEY")
	if (sfPassword == "") == (sfPrivateKey == "") {
		fmt.Fprintln(os.Stderr, "set exactly one of SNOWFLAKE_PASSWORD or SNOWFLAKE_PRIVATE_KEY")
		return 1
	}

	sfConfig := &gosnowflake.Config{
		Account:   sfAccount,
		User:      sfUser,
		Role:      sfRole,
		Warehouse: sfWarehouse, // may be "" — fine for most DDL
	}

	switch {
	case sfPrivateKey != "":
		key, err := parsePrivateKeyPEM(sfPrivateKey)
		if err != nil {
			fmt.Fprintln(os.Stderr, "failed to parse private key")
			return 1
		}
		sfConfig.Authenticator = gosnowflake.AuthTypeJwt
		sfConfig.PrivateKey = key
	case sfPassword != "":
		sfConfig.Password = sfPassword
	}

	dsn, err := gosnowflake.DSN(sfConfig)
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to build DSN")
		return 1
	}

	sfDB, err = sql.Open("snowflake", dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to open Snowflake connection")
		return 1
	}

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer pingCancel()

	defer func() { _ = sfDB.Close() }()
	var org, account, user, role string
	err = sfDB.QueryRowContext(pingCtx, "SELECT CURRENT_ORGANIZATION_NAME(), CURRENT_ACCOUNT_NAME(), CURRENT_USER(), CURRENT_ROLE()").Scan(&org, &account, &user, &role)
	if err != nil || run.CheckSession(org+"-"+account, user, role) != nil {
		fmt.Fprintln(os.Stderr, "sandbox session identity check failed")
		return 1
	}
	if err := run.Record("provision", "isolated-cluster", run.Prefix); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	// — Locate repo root (for Dockerfile and Helm chart) —
	repoRoot := findRepoRoot()

	// — Build the operator Docker image —
	fmt.Println("==> Building operator Docker image")

	// Detect the host architecture so the binary matches the k3s container.
	arch := runtime.GOARCH
	if err := runCmd(repoRoot, "docker", "build",
		"--build-arg", "TARGETARCH="+arch,
		"--no-cache",
		"-t", operatorImage, "."); err != nil {
		fmt.Fprintf(os.Stderr, "failed to build Docker image: %v\n", err)
		return 1
	}

	// — Start k3s testcontainer —
	fmt.Println("==> Starting k3s testcontainer")
	ctx := context.Background()

	k3sContainer, err := k3s.Run(ctx, k3sImage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to start k3s container: %v\n", err)
		return 1
	}

	defer func() {
		fmt.Println("==> Terminating k3s testcontainer")
		if err := k3sContainer.Terminate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "failed to terminate k3s container")
			exitCode = 1
		} else if err := run.Record("removed", "isolated-cluster", run.Prefix); err != nil {
			exitCode = 1
			fmt.Fprintln(os.Stderr, err)
		}
	}()

	// — Load the operator image into k3s —
	fmt.Println("==> Loading operator image into k3s")
	if err := k3sContainer.LoadImages(ctx, operatorImage); err != nil {
		fmt.Fprintf(os.Stderr, "failed to load image into k3s: %v\n", err)
		return 1
	}

	// — Extract kubeconfig and write to temp file (for helm + k8s clients) —
	kubeConfigBytes, err := k3sContainer.GetKubeConfig(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to get kubeconfig from k3s: %v\n", err)
		return 1
	}

	kubeconfigFile, err := os.CreateTemp("", "snowplane-e2e-kubeconfig-*.yaml")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create temp kubeconfig: %v\n", err)
		return 1
	}
	defer func() { _ = os.Remove(kubeconfigFile.Name()) }()

	if _, err := kubeconfigFile.Write(kubeConfigBytes); err != nil {
		fmt.Fprintf(os.Stderr, "failed to write kubeconfig: %v\n", err)
		return 1
	}
	if err := kubeconfigFile.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to close kubeconfig file: %v\n", err)
		return 1
	}

	kubeconfigPath := kubeconfigFile.Name()

	// — Build k8s clients from kubeconfig —
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to build kubeconfig: %v\n", err)
		return 1
	}

	k8sClient, err = kubernetes.NewForConfig(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create kubernetes client: %v\n", err)
		return 1
	}

	dynamicClient, err = dynamic.NewForConfig(config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create dynamic client: %v\n", err)
		return 1
	}

	// — Wait for k3s to be fully ready —
	fmt.Println("==> Waiting for k3s cluster to be ready")
	if err := waitForClusterReady(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "k3s cluster not ready: %v\n", err)
		return 1
	}

	// — Install CRDs via kubectl apply —
	fmt.Println("==> Installing CRDs")
	crdDir := filepath.Join(repoRoot, "config", "crd", "bases")
	if err := runCmd(repoRoot, "kubectl", "--kubeconfig", kubeconfigPath, "apply", "--server-side", "--force-conflicts", "-f", crdDir); err != nil {
		fmt.Fprintf(os.Stderr, "failed to install CRDs: %v\n", err)
		return 1
	}

	// — Deploy operator via Helm —
	fmt.Println("==> Deploying operator via Helm")
	chartDir := filepath.Join(repoRoot, "charts", "snowplane")
	if err := runCmd(repoRoot, "helm", "upgrade", "--install", "snowplane", chartDir,
		"--kubeconfig", kubeconfigPath,
		"--namespace", testNamespace, "--create-namespace",
		"--skip-crds",
		"--set", "image.repository=snowplane",
		"--set", "image.tag=e2e",
		"--set", "image.pullPolicy=Never",
		"--set", "leaderElection.enabled=false",
		"--set", "controller.requeueInterval=10s",
		"--set", "controller.enableAlphaResources=true",
		"--set", "rbac.secrets.write=true",
		"--set", "rbac.configMaps.write=true",
		"--set", "networkPolicy.enabled=false",
		"--wait", "--timeout", "120s",
	); err != nil {
		fmt.Fprintf(os.Stderr, "failed to deploy Helm chart: %v\n", err)
		return 1
	}

	// — Wait for operator deployment to be ready —
	fmt.Println("==> Waiting for operator deployment")
	if err := runCmd(repoRoot, "kubectl", "--kubeconfig", kubeconfigPath,
		"-n", testNamespace, "rollout", "status", "deployment/snowplane", "--timeout=120s",
	); err != nil {
		fmt.Fprintf(os.Stderr, "operator deployment not ready: %v\n", err)
		return 1
	}

	// — Create Snowflake credentials Secret + ProviderConfig —
	fmt.Println("==> Creating Snowflake credentials and ProviderConfig")
	if err := setupSnowflakeCredentials(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "failed to configure sandbox provider")
		return 1
	}

	// — Wait for ProviderConfig to become Ready before running tests —
	// The controller needs time to sync informer caches for all CRDs and
	// reconcile the ProviderConfig (which connects to Snowflake). Without
	// this wait the first test may create a CR before the controller is
	// fully operational, causing a timeout.
	fmt.Println("==> Waiting for ProviderConfig to become Ready")
	pcReady := false
	deadline := time.Now().Add(defaultTimeout)
	for time.Now().Before(deadline) {
		if isReady(gvrProviderConfig, "default") {
			pcReady = true
			break
		}
		time.Sleep(defaultInterval)
	}
	if !pcReady {
		fmt.Fprintln(os.Stderr, "sandbox ProviderConfig did not become Ready")
		return 1
	}
	// The disposable cluster is terminated by the deferred cleanup above.
	// Retained remote objects stay in the ledger for the designated owner.
	// Never sweep the account by prefix or bypass controller finalizers.
	return m.Run()
}

// ---------------------------------------------------------------------------
// k3s testcontainer helpers
// ---------------------------------------------------------------------------

// findRepoRoot walks up from the test directory to find the project root
// containing go.mod.
func findRepoRoot() string {
	dir, err := filepath.Abs(filepath.Join(".", "..", ".."))
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to resolve repo root: %v\n", err)
		os.Exit(1)
	}

	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		fmt.Fprintf(os.Stderr, "repo root %s does not contain go.mod: %v\n", dir, err)
		os.Exit(1)
	}

	return dir
}

// runCmd executes a command with stdout/stderr forwarded to the test process.
func runCmd(dir string, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	fmt.Printf("    + %s %s\n", name, strings.Join(args, " "))

	return cmd.Run()
}

// waitForClusterReady polls until at least one k3s node reports Ready.
func waitForClusterReady(ctx context.Context) error {
	deadline := time.After(2 * time.Minute)
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()

	for {
		select {
		case <-deadline:
			return fmt.Errorf("timed out waiting for k3s nodes to be ready")
		case <-tick.C:
			nodes, err := k8sClient.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
			if err != nil {
				continue
			}

			for i := range nodes.Items {
				for _, cond := range nodes.Items[i].Status.Conditions {
					if cond.Type == corev1.NodeReady && cond.Status == corev1.ConditionTrue {
						return nil
					}
				}
			}
		}
	}
}

// setupSnowflakeCredentials creates the Secret and ProviderConfig CR that the
// operator needs to connect to Snowflake.
func setupSnowflakeCredentials(ctx context.Context) error {
	authType, secretKey, value := "UsernamePassword", "password", sfPassword
	if sfPrivateKey != "" {
		authType, secretKey, value = "KeyPair", "privateKey", sfPrivateKey
	}
	// Only the fresh cluster receives this secret. Do not copy it to a
	// temporary file, child process, command line or provider manifest.
	const secretName = "snowflake-credentials"
	if err := liveRun.Record("configure", "cluster-secret", liveRun.Prefix); err != nil {
		return err
	}
	_, err := k8sClient.CoreV1().Secrets(testNamespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: testNamespace},
		Data:       map[string][]byte{secretKey: []byte(value)},
	}, metav1.CreateOptions{})
	if err != nil {
		return err
	}
	spec := map[string]any{
		"account": sfAccount, "user": sfUser, "role": sfRole, "authenticationType": authType,
		"credentials": map[string]any{"secretRef": map[string]any{"name": secretName, "key": secretKey}},
	}
	if sfWarehouse != "" {
		spec["warehouse"] = sfWarehouse
	}
	if err := liveRun.Record("configure", "provider", liveRun.Prefix); err != nil {
		return err
	}
	_, err = dynamicClient.Resource(gvrProviderConfig).Namespace(testNamespace).Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": gvrProviderConfig.GroupVersion().String(), "kind": "ProviderConfig",
			"metadata": map[string]any{"namespace": testNamespace, "name": providerName},
			"spec":     spec,
		},
	}, metav1.CreateOptions{})
	return err
}

// ---------------------------------------------------------------------------
// Snowflake SQL helpers
// ---------------------------------------------------------------------------

func sfExec(t *testing.T, query string) {
	t.Helper()
	// These fixtures use one statement with quoted, run-scoped identifiers.
	// Keep the statement body out of both the ledger and test failure output.
	parts := strings.Split(query, `"`)
	require.GreaterOrEqual(t, len(parts), 3)
	require.NotContains(t, query, ";")
	for i := 1; i < len(parts); i += 2 {
		require.NoError(t, liveRun.Record("sql-intent", "fixture", parts[i]))
	}
	execCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := sfDB.ExecContext(execCtx, query); err != nil {
		t.Fatal("sandbox statement failed")
	}
}

func sfExists(t *testing.T, resourceType, name string) bool {
	t.Helper()
	return showExists(t, fmt.Sprintf("SHOW %s LIKE '%s'", resourceType, sqlbuilder.EscapeLikePattern(name)))
}

func sfExistsInDB(t *testing.T, resourceType, dbName, name string) bool {
	t.Helper()
	return showExists(t, fmt.Sprintf("SHOW %s LIKE '%s' IN DATABASE %s", resourceType, sqlbuilder.EscapeLikePattern(name), sqlbuilder.QuoteIdentifier(dbName)))
}

func sfExistsInSchema(t *testing.T, resourceType, dbName, schemaName, name string) bool {
	t.Helper()
	return showExists(t, fmt.Sprintf("SHOW %s LIKE '%s' IN SCHEMA %s.%s", resourceType, sqlbuilder.EscapeLikePattern(name), sqlbuilder.QuoteIdentifier(dbName), sqlbuilder.QuoteIdentifier(schemaName)))
}

// A failed SHOW cannot establish absence, especially during cleanup.
func showExists(t *testing.T, query string) bool {
	t.Helper()
	qCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := sfDB.QueryContext(qCtx, query)
	if err != nil {
		t.Error("could not verify Snowflake object existence")
		return false
	}
	defer func() { _ = rows.Close() }()
	exists := rows.Next()
	if rows.Err() != nil {
		t.Error("could not read Snowflake object status")
	}
	return exists
}

func sfGetComment(t *testing.T, resourceType, name string) string {
	t.Helper()
	qCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	query := fmt.Sprintf("SHOW %s LIKE '%s'", resourceType, sqlbuilder.EscapeLikePattern(name))
	rows, err := sfDB.QueryContext(qCtx, query)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return ""
	}
	cols, _ := rows.Columns()
	values := make([]interface{}, len(cols))
	ptrs := make([]interface{}, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return ""
	}
	for i, col := range cols {
		if strings.EqualFold(col, "comment") {
			if values[i] == nil {
				return ""
			}
			return fmt.Sprintf("%v", values[i])
		}
	}
	return ""
}

func sfGetSchemaComment(t *testing.T, dbName, schemaName string) string {
	t.Helper()
	qCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	query := fmt.Sprintf("SHOW SCHEMAS LIKE '%s' IN DATABASE %s", sqlbuilder.EscapeLikePattern(schemaName), sqlbuilder.QuoteIdentifier(dbName))
	rows, err := sfDB.QueryContext(qCtx, query)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return ""
	}
	cols, _ := rows.Columns()
	values := make([]interface{}, len(cols))
	ptrs := make([]interface{}, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return ""
	}
	for i, col := range cols {
		if strings.EqualFold(col, "comment") {
			if values[i] == nil {
				return ""
			}
			return fmt.Sprintf("%v", values[i])
		}
	}
	return ""
}

func sfDrop(t *testing.T, resourceType, name string) {
	t.Helper()
	dropFixture(t, resourceType, name)
}

func sfDropInSchema(t *testing.T, resourceType, dbName, schemaName, name string) {
	t.Helper()
	dropFixture(t, resourceType, dbName, schemaName, name)
}

func dropFixture(t *testing.T, kind string, names ...string) {
	t.Helper()
	require.Contains(t, []string{"DATABASE", "INTEGRATION", "WAREHOUSE", "TABLE"}, kind)
	quoted := make([]string, len(names))
	for i, name := range names {
		require.NoError(t, liveRun.Record("cleanup-intent", kind, name))
		quoted[i] = sqlbuilder.QuoteIdentifier(name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := sfDB.ExecContext(ctx, "DROP "+kind+" IF EXISTS "+strings.Join(quoted, ".")); err != nil {
		t.Error("sandbox fixture cleanup failed, see the protected ledger")
		return
	}
	require.NoError(t, liveRun.Record("removed", kind, names[len(names)-1]))
}

// ---------------------------------------------------------------------------
// Kubernetes helpers
// ---------------------------------------------------------------------------

func createCR(t *testing.T, gvr schema.GroupVersionResource, obj *unstructured.Unstructured) func() {
	t.Helper()
	ns := obj.GetNamespace()
	if ns == "" {
		ns = testNamespace
		obj.SetNamespace(ns)
	}
	require.Equal(t, testNamespace, ns)
	resource := gvr.Resource
	require.NoError(t, liveRun.Record("create-intent", resource, obj.GetName()))
	if target, found, err := unstructured.NestedString(obj.Object, "spec", "name"); err != nil {
		t.Fatal("invalid fixture name")
	} else if found {
		require.NoError(t, liveRun.Record("remote-intent", resource, target))
	}
	// Opt in only for fixtures whose tests explicitly exercise typed cleanup.
	if gvr != gvrDatabase && gvr != gvrSchema && gvr != gvrFieldExport {
		if _, found, _ := unstructured.NestedString(obj.Object, "spec", "deletionPolicy"); !found {
			withDeletionPolicy(obj, "Delete")
		}
	}
	created, err := dynamicClient.Resource(gvr).Namespace(ns).Create(context.Background(), obj, metav1.CreateOptions{})
	require.NoError(t, err, "failed to create %s/%s", gvr.Resource, obj.GetName())
	return func() {
		_, err := dynamicClient.Resource(gvr).Namespace(ns).Get(context.Background(), created.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return
		}
		require.NoError(t, err)
		deleteCR(t, gvr, created.GetName())
	}
}

func getCR(t *testing.T, gvr schema.GroupVersionResource, name string) *unstructured.Unstructured {
	t.Helper()
	obj, err := dynamicClient.Resource(gvr).Namespace(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err, "failed to get %s/%s", gvr.Resource, name)
	return obj
}

func updateCR(t *testing.T, gvr schema.GroupVersionResource, name string, mutate func(*unstructured.Unstructured)) {
	t.Helper()
	obj := getCR(t, gvr, name)
	mutate(obj)
	require.NoError(t, liveRun.Record("update-intent", gvr.Resource, name))
	_, err := dynamicClient.Resource(gvr).Namespace(testNamespace).Update(context.Background(), obj, metav1.UpdateOptions{})
	require.NoError(t, err, "failed to update %s/%s", gvr.Resource, name)
}

func deleteCR(t *testing.T, gvr schema.GroupVersionResource, name string) {
	t.Helper()
	require.NoError(t, liveRun.Record("delete-intent", gvr.Resource, name))
	err := dynamicClient.Resource(gvr).Namespace(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return
	}
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, getErr := dynamicClient.Resource(gvr).Namespace(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
		return apierrors.IsNotFound(getErr)
	}, defaultTimeout, defaultInterval, "CR %s/%s was not deleted in time", gvr.Resource, name)
	require.NoError(t, liveRun.Record("cr-removed", gvr.Resource, name))
}

func waitForReady(t *testing.T, gvr schema.GroupVersionResource, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return isReady(gvr, name)
	}, defaultTimeout, defaultInterval, "%s/%s did not become Ready", gvr.Resource, name)
}

func isReady(gvr schema.GroupVersionResource, name string) bool {
	obj, err := dynamicClient.Resource(gvr).Namespace(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return false
	}
	conditions, found, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}
	for _, c := range conditions {
		cm, ok := c.(map[string]interface{})
		if !ok {
			continue
		}
		if obj.GetDeletionTimestamp() == nil && cm["type"] == "Ready" && cm["status"] == "True" && cm["observedGeneration"] == obj.GetGeneration() {
			return true
		}
	}
	return false
}

func getStatusField(t *testing.T, gvr schema.GroupVersionResource, name string, fields ...string) interface{} {
	t.Helper()
	obj := getCR(t, gvr, name)
	path := append([]string{"status"}, fields...)
	val, found, err := unstructured.NestedFieldNoCopy(obj.Object, path...)
	require.NoError(t, err)
	require.True(t, found, "status field %v not found in %s/%s", fields, gvr.Resource, name)
	return val
}

func getConditionReason(t *testing.T, gvr schema.GroupVersionResource, name, condType string) string {
	t.Helper()
	obj := getCR(t, gvr, name)
	conditions, found, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if !found {
		return ""
	}
	for _, c := range conditions {
		cm, ok := c.(map[string]interface{})
		if !ok {
			continue
		}
		if cm["type"] == condType {
			if r, ok := cm["reason"].(string); ok {
				return r
			}
		}
	}
	return ""
}

func getSecret(t *testing.T, ns, name string) *corev1.Secret {
	t.Helper()
	s, err := k8sClient.CoreV1().Secrets(ns).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return s
}

func waitForConfigMapKey(t *testing.T, ns, name, key string) string {
	t.Helper()
	var val string
	require.Eventually(t, func() bool {
		cm, err := k8sClient.CoreV1().ConfigMaps(ns).Get(context.Background(), name, metav1.GetOptions{})
		if err != nil {
			return false
		}
		v, ok := cm.Data[key]
		if ok {
			val = v
		}
		return ok
	}, defaultTimeout, defaultInterval, "ConfigMap %s/%s did not get key %s", ns, name, key)
	return val
}

func waitForCRDeleted(t *testing.T, gvr schema.GroupVersionResource, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := dynamicClient.Resource(gvr).Namespace(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
		return apierrors.IsNotFound(err)
	}, defaultTimeout, defaultInterval, "%s/%s still exists", gvr.Resource, name)
}

// ---------------------------------------------------------------------------
// CR builders
// ---------------------------------------------------------------------------

func newDatabaseCR(name, sfName, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "Database",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":    sfName,
				"comment": comment,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newSchemaCR(name, sfName, dbRefName, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "Schema",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":    sfName,
				"comment": comment,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newWarehouseCR(name, sfName, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "Warehouse",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":               sfName,
				"warehouseSize":      "XSMALL",
				"initiallySuspended": true,
				"autoSuspend":        int64(60),
				"autoResume":         true,
				"comment":            comment,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newUserCR(name, sfName, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "User",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":    sfName,
				"comment": comment,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newAccountRoleCR(name, sfName, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "AccountRole",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":    sfName,
				"comment": comment,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newDatabaseRoleCR(name, sfName, dbRefName, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "DatabaseRole",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":    sfName,
				"comment": comment,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newTableCR(name, sfName, dbRefName, schemaRefName string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "Table",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name": sfName,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"schemaRef": map[string]interface{}{
					"name": schemaRefName,
				},
				"columns": []interface{}{
					map[string]interface{}{
						"name": "ID",
						"type": "NUMBER(38,0)",
					},
					map[string]interface{}{
						"name":    "NAME",
						"type":    "VARCHAR(100)",
						"comment": "e2e test column",
					},
				},
				"comment": "e2e test table",
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newViewCR(name, sfName, dbRefName, schemaRefName, statement string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "View",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":      sfName,
				"statement": statement,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"schemaRef": map[string]interface{}{
					"name": schemaRefName,
				},
				"comment": "e2e test view",
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newFieldExportCR(name, sourceKind, sourceName, path, targetKind, targetName, targetKey string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "FieldExport",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"from": map[string]interface{}{
					"resource": map[string]interface{}{
						"kind": sourceKind,
						"name": sourceName,
					},
					"path": path,
				},
				"to": map[string]interface{}{
					"kind": targetKind,
					"name": targetName,
					"key":  targetKey,
				},
			},
		},
	}
}

func newGrantPrivilegesToAccountRoleCR(name, privilege, accountRole string, on map[string]interface{}) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "GrantPrivilegesToAccountRole",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"privilege":   privilege,
				"accountRole": accountRole,
				"on":          on,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newGrantPrivilegesToDatabaseRoleCR(name, privilege, databaseRole string, on map[string]interface{}) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "GrantPrivilegesToDatabaseRole",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"privilege":    privilege,
				"databaseRole": databaseRole,
				"on":           on,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newNetworkPolicyCR(name, sfName string, allowedIPs []interface{}, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "NetworkPolicy",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":          sfName,
				"allowedIPList": allowedIPs,
				"comment":       comment,
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newPasswordPolicyCR(name, sfName, dbRefName, schemaRefName string, minLen int64, comment string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "PasswordPolicy",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":              sfName,
				"passwordMinLength": minLen,
				"comment":           comment,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"schemaRef": map[string]interface{}{
					"name": schemaRefName,
				},
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newMaskingPolicyCR(name, sfName, dbRefName, schemaRefName, body string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "MaskingPolicy",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name": sfName,
				"signature": []interface{}{
					map[string]interface{}{"name": "val", "type": "VARCHAR"},
				},
				"body": body,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"schemaRef": map[string]interface{}{
					"name": schemaRefName,
				},
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newTaskCR(name, sfName, dbRefName, schemaRefName, warehouseName, sqlStatement string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "Task",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":          sfName,
				"sqlStatement":  sqlStatement,
				"comment":       "e2e test task",
				"schedule":      "60 MINUTE",
				"warehouseName": warehouseName,
				"suspend":       true,
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"schemaRef": map[string]interface{}{
					"name": schemaRefName,
				},
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newStreamOnTableCR(name, sfName, dbRefName, schemaRefName, table string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "StreamOnTable",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": map[string]interface{}{
				"name":      sfName,
				"tableName": table,
				"comment":   "e2e test stream on table",
				"databaseRef": map[string]interface{}{
					"name": dbRefName,
				},
				"schemaRef": map[string]interface{}{
					"name": schemaRefName,
				},
				"providerRef": map[string]interface{}{
					"name": providerName,
				},
			},
		},
	}
}

func newAPIIntegrationCR(name, sfName string, allowedPrefixes []interface{}, comment string) *unstructured.Unstructured {
	spec := map[string]interface{}{
		"name":               sfName,
		"apiProvider":        "git_https_api",
		"apiAllowedPrefixes": allowedPrefixes,
		"enabled":            true,
		"providerRef": map[string]interface{}{
			"name": providerName,
		},
	}

	if comment != "" {
		spec["comment"] = comment
	}

	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snowplane.hupe1980.github.io/v1alpha1",
			"kind":       "APIIntegration",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": testNamespace,
			},
			"spec": spec,
		},
	}
}

// sfGrantExists checks whether a specific privilege grant exists on a role.
func sfGrantExists(t *testing.T, roleName, privilege, grantedOn, objectName string) bool {
	t.Helper()
	qCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	query := fmt.Sprintf("SHOW GRANTS TO ROLE %s", sqlbuilder.QuoteIdentifier(roleName))
	rows, err := sfDB.QueryContext(qCtx, query)
	if err != nil {
		t.Error("could not verify grant")
		return false
	}
	defer func() { _ = rows.Close() }()

	cols, _ := rows.Columns()
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Error("could not read verification result")
			continue
		}
		colMap := make(map[string]string, len(cols))
		for i, c := range cols {
			if vals[i] != nil {
				colMap[strings.ToLower(c)] = fmt.Sprintf("%v", vals[i])
			}
		}
		if strings.EqualFold(colMap["privilege"], privilege) &&
			strings.EqualFold(colMap["granted_on"], grantedOn) &&
			strings.Contains(strings.ToUpper(colMap["name"]), strings.ToUpper(objectName)) {
			return true
		}
	}
	if rows.Err() != nil {
		t.Error("could not verify grant")
	}
	return false
}

func withDeletionPolicy(obj *unstructured.Unstructured, policy string) *unstructured.Unstructured {
	_ = unstructured.SetNestedField(obj.Object, policy, "spec", "deletionPolicy")
	return obj
}

func uniqueName(base string) string {
	return fmt.Sprintf("%s%s_%d", liveRun.Prefix, strings.ToUpper(base), sequence.Add(1))
}

func k8sName(sfName string) string {
	return strings.ToLower(strings.ReplaceAll(sfName, "_", "-"))
}

// parsePrivateKeyPEM decodes a PEM-encoded RSA private key (PKCS#8 or PKCS#1).
func parsePrivateKeyPEM(pemData string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemData))
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block")
	}

	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("PKCS8 key is not RSA")
		}
		return rsaKey, nil
	}

	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing private key (tried PKCS8 and PKCS1): %w", err)
	}
	return key, nil
}
