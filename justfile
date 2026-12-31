# Justfile for Snowplane
# https://github.com/casey/just

# Default recipe
default: build

# Build the controller manager binary
build:
    go build -o bin/manager ./cmd/manager

# Run unit tests with coverage
test:
    go test -race -coverprofile=coverage.out -covermode=atomic ./...
    @go tool cover -func=coverage.out | tail -1

# Run tests in short mode
test-short:
    go test -short -race ./...

# Run envtest with the Kubernetes minor used by go.mod or a preinstalled asset path
test-integration:
    KUBEBUILDER_ASSETS="${KUBEBUILDER_ASSETS:-$(setup-envtest use -p path 1.35.x)}" go test -tags integration -v -timeout 600s -count=1 ./test/integration/ ./cmd/dbtrelease

# Verify the local Snowflake connection and read metadata without changing objects
test-live-read:
    go test -tags live -count=1 -v -timeout 90s ./test/live

# Run live Snowflake tests in an approved sandbox with a disposable k3s cluster
test-e2e:
    go test -tags e2e -v -timeout 20m -count=1 ./test/e2e/

# Bootstrap kind cluster for manual / interactive E2E testing
e2e-setup-kind:
    ./hack/setup-e2e-kind.sh

# Tear down kind cluster after manual E2E testing
e2e-teardown-kind:
    ./hack/teardown-e2e-kind.sh

# Run linter
lint:
    golangci-lint run ./...

# Format code
fmt:
    go fmt ./...
    goimports -w -local github.com/hupe1980/snowplane .

# Vet code
vet:
    go vet ./...

# Build the pinned scanner with the same Go toolchain that loads the packages.
security:
    go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

# Build Docker image
docker-build img='ghcr.io/hupe1980/snowplane:dev':
    docker build -t {{img}} .

# Run controller locally
run:
    go run ./cmd/manager

# Install CRDs to cluster
install:
    kubectl apply -f config/crd/bases/

# Uninstall CRDs from cluster
uninstall:
    kubectl delete -f config/crd/bases/

# Run static, unit, build and packaging checks. Run test-integration and site-check separately.
ci: lint vet security test build verify-crds verify-helm verify-fieldexport-kinds

# Generate deepcopy methods, CRD manifests, and accessor boilerplate
generate:
    go run hack/gen-accessors/main.go
    go tool controller-gen object paths="./api/v1alpha1"
    go tool controller-gen crd paths="./api/..." output:crd:artifacts:config=config/crd/bases

# Generate CRD manifests only
manifests:
    go tool controller-gen crd paths="./api/..." output:crd:artifacts:config=config/crd/bases

# Sync generated CRDs into the Helm chart
sync-crds: manifests
    cp config/crd/bases/*.yaml charts/snowplane/crds/

# Rebuild in an empty snapshot and check both CRD trees, accessors and registry
verify-crds:
    go run ./hack/verify-release schema

# Verify FieldExport CEL kind allowlist matches the gen-accessors registry (CI check)
verify-fieldexport-kinds:
    @go test ./api/v1alpha1/ -run TestFieldExportCELKindsInSync -count=1

# Lint the Helm chart
helm-lint:
    helm lint charts/snowplane/

# Render Helm chart templates (dry-run validation)
helm-template:
    helm template snowplane charts/snowplane/

# Verify Helm chart lints and templates render cleanly (CI check)
verify-helm: helm-lint
    @helm template snowplane charts/snowplane/ > /dev/null

# Clean build artifacts
clean:
    rm -rf bin/ coverage.out

# Render the resource reference from the same CRDs shipped by Helm.
site-reference:
    go run ./hack/gen-reference

site-build: site-reference
    zola --root site build

site-check: site-reference
    zola --root site check --skip-external-links
    zola --root site build
    go test -count=1 -tags sitecheck ./hack/gen-reference

site-serve: site-reference
    zola --root site serve
