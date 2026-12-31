// Package provider contains shared utilities for resolving ProviderConfig
// resources and building Snowflake client configurations.
package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/circuitbreaker"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/metrics"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// ErrProviderConfigNotReady is returned when the referenced ProviderConfig
// exists but has not reached the Ready condition.
var ErrProviderConfigNotReady = errors.New("ProviderConfig not ready")

// ProviderCacheKey returns the namespace-qualified cache key for a
// ProviderConfig. All subsystems (ClientFactory, RateLimiter, CircuitBreaker,
// metrics) must use this key to avoid cross-namespace collisions when two
// ProviderConfigs share the same name in different namespaces.
func ProviderCacheKey(namespace, name string) string {
	return namespace + "/" + name
}

// ResolvedProvider contains the resolved Snowflake client along with
// provider metadata useful for structured logging and metrics.
type ResolvedProvider struct {
	Source    *snowplanev1alpha1.ObservationSource
	ParentUID string
	// Revalidate checks credentials and authorization with a direct read before a write.
	Revalidate func(context.Context, client.Reader) error
	Client     clientfactory.SnowflakeClient
	CacheKey   string // Namespace-qualified key (e.g. "system/default") for cache/metrics
	Name       string // ProviderConfig name (e.g. "default")
	Account    string // Snowflake account identifier (e.g. "orgname-accountname")
	Region     string // Legacy account locators also need a region.
	UseRole    string // Approved role override for a scoped connection, if requested.

	// AllowedDatabases is the ProviderConfig's database restriction list.
	// Empty means all databases are allowed.
	AllowedDatabases []string

	// AllowedSchemas is the ProviderConfig's schema restriction list.
	// Empty means all schemas are allowed. Entries may be "SCHEMA" or "DATABASE.SCHEMA".
	AllowedSchemas []string

	// AllowedRefNamespaces is the ProviderConfig's cross-namespace reference restriction.
	// Empty permits only local references.
	AllowedRefNamespaces []string
}

// Resource supplies the lifecycle and role used to authorize a provider request.
type Resource interface {
	conditions.ConditionedObject
	GetDeletionTimestamp() *metav1.Time
	GetUseRole() *string
}

// CredentialRevision identifies the Secret used to establish a connection.
type CredentialRevision struct {
	key     types.NamespacedName
	uid     types.UID
	version string
}

// Version identifies an observation epoch without publishing the Secret
// name, UID, resource version or a digest of any credential bytes.
func (v *CredentialRevision) Version() string {
	if v == nil {
		return "workload-identity"
	}
	if v.uid == "" || v.version == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(string(v.uid)+"\x00"+v.version)))
}

// Compare the exact input revision without fetching the credential bytes
// again. Workload identity has no Kubernetes Secret to check.
func (v *CredentialRevision) current(ctx context.Context, r client.Reader) bool {
	if v == nil {
		return true
	}
	if v.uid == "" || v.version == "" {
		return false
	}
	var current metav1.PartialObjectMetadata
	current.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
	return r.Get(ctx, v.key, &current) == nil && current.DeletionTimestamp.IsZero() &&
		current.UID == v.uid && current.ResourceVersion == v.version
}

// LoadConfig reads one credential snapshot. Callers must clear the returned
// secret bytes after use. The revision only holds Kubernetes metadata.
func LoadConfig(ctx context.Context, c client.Reader, pc *snowplanev1alpha1.ProviderConfig) (snowflake.Config, *CredentialRevision, error) {
	if pc.Spec.AuthenticationType == snowplanev1alpha1.AuthenticationTypeWorkloadIdentity {
		cfg, err := BuildSnowflakeConfig(pc, nil)
		return cfg, nil, err
	}
	ref := pc.Spec.Credentials.SecretRef
	if ref == nil {
		return snowflake.Config{}, nil, fmt.Errorf("spec.credentials.secretRef is required for %s authentication", pc.Spec.AuthenticationType)
	}
	key := types.NamespacedName{Name: ref.Name, Namespace: ref.Namespace}
	if key.Namespace == "" {
		key.Namespace = pc.Namespace
	}
	if key.Namespace != pc.Namespace {
		return snowflake.Config{}, nil, errors.New("credentials must stay in the provider namespace")
	}
	secret := &corev1.Secret{}
	if err := c.Get(ctx, key, secret); err != nil {
		return snowflake.Config{}, nil, fmt.Errorf("fetching secret %q: %w", key, err)
	}
	if !secret.DeletionTimestamp.IsZero() {
		return snowflake.Config{}, nil, errors.New("provider credential Secret is terminating")
	}
	cfg, err := BuildSnowflakeConfig(pc, secret)
	return cfg, &CredentialRevision{key: key, uid: secret.UID, version: secret.ResourceVersion}, err
}

// readyFor rejects stale Ready conditions after a spec edit. During provider
// deletion, only dependents running cleanup may use the last verified connection.
func readyFor(pc *snowplanev1alpha1.ProviderConfig, obj Resource) bool {
	ready := conditions.Get(pc, snowplanev1alpha1.TypeReady)
	if ready == nil || ready.ObservedGeneration != pc.Generation {
		return false
	}
	if pc.DeletionTimestamp.IsZero() {
		return ready.Status == metav1.ConditionTrue
	}
	if obj.GetDeletionTimestamp().IsZero() {
		return false
	}
	return ready.Status == metav1.ConditionTrue ||
		(ready.Status == metav1.ConditionFalse && ready.Reason == snowplanev1alpha1.ReasonInUse &&
			pc.Status.ObservedGeneration == pc.Generation)
}

// authorizedProvider reads a fresh copy and applies access policy before
// any credentials are loaded. The role is normalized on this copy only.
func authorizedProvider(
	ctx context.Context,
	c client.Reader,
	factory *clientfactory.ClientFactory,
	obj Resource,
	pcKey types.NamespacedName,
	namespace string,
) (*snowplanev1alpha1.ProviderConfig, error) {
	pc := &snowplanev1alpha1.ProviderConfig{}
	if err := c.Get(ctx, pcKey, pc); err != nil {
		msg := fmt.Sprintf("ProviderConfig %q not found: %v", pcKey.Name, err)
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyWait, msg)

		return nil, fmt.Errorf("fetching ProviderConfig: %w", err)
	}

	if allowed, err := permitted(ctx, c, pc, obj, namespace); err != nil {
		msg := fmt.Sprintf("namespace evaluation error for ProviderConfig %q: %v", pcKey.Name, err)
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonNamespaceNotAllowed, msg)

		return nil, fmt.Errorf("namespace evaluation failed: %w", err)
	} else if !allowed {
		msg := fmt.Sprintf("namespace %q is not allowed to use ProviderConfig %q", namespace, pcKey.Name)
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonNamespaceNotAllowed, msg)

		return nil, fmt.Errorf("namespace not allowed: %s", msg)
	}

	if !readyFor(pc, obj) {
		msg := fmt.Sprintf("ProviderConfig %q is not ready", pcKey)
		if !pc.DeletionTimestamp.IsZero() && obj.GetDeletionTimestamp().IsZero() {
			msg = fmt.Sprintf("ProviderConfig %q is terminating and only permits cleanup", pcKey)
		}
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyWait, msg)
		return nil, fmt.Errorf("%w: %s", ErrProviderConfigNotReady, msg)
	}

	// Recheck on each request. The manager's role policy may have changed
	// since the provider controller last wrote status.
	role, err := factory.ResolveRole(pc.Spec.Role)
	if err != nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonRoleNotAllowed, err.Error())
		return nil, err
	}
	pc.Spec.Role = role
	return pc, nil
}

// ResolveClient resolves the Snowflake client for a managed resource by
// looking up the ProviderConfig and its referenced credentials Secret.
// It sets appropriate conditions on the object when resolution fails.
// If a rate limiter is provided, it rate-limits the call per provider.
// If a circuit breaker is provided, it short-circuits calls to failing providers.
//
// Returns a ResolvedProvider containing the client plus provider metadata
// (name and account) for structured log enrichment.
func ResolveClient(
	ctx context.Context,
	c client.Reader,
	factory *clientfactory.ClientFactory,
	obj Resource,
	providerRef snowplanev1alpha1.ProviderReference,
	namespace string,
	rl *ratelimit.Limiter,
	cb *circuitbreaker.Breaker,
	controllerName string,
) (*ResolvedProvider, error) {
	// Look up ProviderConfig. If providerRef.Namespace is set,
	// use it; otherwise fall back to the resource's namespace.
	pcNamespace := namespace
	if providerRef.Namespace != "" {
		pcNamespace = providerRef.Namespace
	}

	pcKey := types.NamespacedName{
		Namespace: pcNamespace,
		Name:      providerRef.Name,
	}

	pc, err := authorizedProvider(ctx, c, factory, obj, pcKey, namespace)
	if err != nil {
		return nil, err
	}
	var useRole string
	if override := obj.GetUseRole(); override != nil {
		useRole, err = factory.ResolveRole(*override)
		if err != nil {
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonRoleNotAllowed, err.Error())
			return nil, err
		}
	}

	cacheKey := ProviderCacheKey(pc.Namespace, pc.Name)

	// Apply rate limiting before acquiring or creating the Snowflake client.
	// Two levels:
	// 1. Per-controller: token bucket keyed by provider+controller, prevents a
	//    noisy controller from starving others.
	// 2. Per-account: aggregate token bucket keyed by provider, caps total QPS
	//    to a single Snowflake account across all controllers.
	if rl != nil {
		controllerWaited, accountWaited, err := rl.Wait(ctx, cacheKey, controllerName)
		if err != nil {
			waitErr := fmt.Errorf("rate limit wait for provider %q controller %q: %w", cacheKey, controllerName, err)
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyWait, waitErr.Error())
			return nil, waitErr
		}

		if controllerWaited {
			metrics.SnowflakeRateLimitWaits.With(prometheus.Labels{"controller": controllerName}).Inc()
		}

		if accountWaited {
			metrics.SnowflakeAccountRateLimitWaits.With(prometheus.Labels{"provider": cacheKey}).Inc()
		}

		// The provider may have started terminating or revoked access while
		// this request was queued. Skip the second lookup on the fast path.
		if controllerWaited || accountWaited {
			pc, err = authorizedProvider(ctx, c, factory, obj, pcKey, namespace)
			if err != nil {
				return nil, err
			}
		}
	}

	// Load secrets after any rate-limit delay so we don't hold stale secret
	// material while queued. A cache hit must clear the owned copy too.
	cfg, credential, err := LoadConfig(ctx, c, pc)
	if err != nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonCredentialsError, err.Error())
		return nil, err
	}
	defer cfg.ZeroizeCredentials()
	version := credential.Version()
	if pc.Status.Identity != nil && (version == "" || version != pc.Status.CredentialVersion) {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyNotReady, "Waiting for ProviderConfig to verify the current credential revision")
		return nil, ErrProviderConfigNotReady
	}
	hash := ComputeHash(cfg, pc.UID, credential)

	// Claim a half-open probe only after all local checks have passed.
	if cb != nil {
		if err := cb.Allow(cacheKey); err != nil {
			msg := fmt.Sprintf("ProviderConfig %q circuit breaker open (consecutive failures exceeded threshold)", pc.Name)
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyNotReady, msg)
			return nil, fmt.Errorf("circuit breaker open for provider %q: %w", cacheKey, err)
		}
	}

	sfClient, err := factory.GetOrCreate(ctx, cacheKey, hash, cfg)
	if err != nil {
		if cb != nil {
			cb.CancelProbe(cacheKey)
		}
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonReconcileError, fmt.Sprintf("failed to create Snowflake client: %v", err))
		return nil, err
	}

	identity, err := VerifiedIdentity(ctx, sfClient, pc)
	if err != nil || (identity != nil && pc.Status.Identity == nil) {
		if cb != nil {
			cb.CancelProbe(cacheKey)
		}
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyNotReady, "Waiting for a matching verified provider session")
		return nil, ErrProviderConfigNotReady
	}
	resolved := &ResolvedProvider{
		Client:               sfClient,
		CacheKey:             cacheKey,
		Name:                 pc.Name,
		Account:              pc.Spec.Account,
		Region:               pc.Spec.Region,
		UseRole:              useRole,
		AllowedDatabases:     pc.Spec.AllowedDatabases,
		AllowedSchemas:       pc.Spec.AllowedSchemas,
		AllowedRefNamespaces: pc.Spec.AllowedRefNamespaces,
	}
	if identity != nil {
		resolved.Account = identity.Account
		resolved.Region = identity.Region
		resolved.Source = &snowplanev1alpha1.ObservationSource{ProviderIdentity: *identity, ProviderUID: string(pc.UID), ProviderGeneration: pc.Generation, CredentialVersion: version}
		if d := pc.Spec.Delegation; d != nil {
			resolved.ParentUID = d.DatabaseUID
		}
		resolved.Revalidate = func(ctx context.Context, r client.Reader) error {
			fresh, err := authorizedProvider(ctx, r, factory, obj, pcKey, namespace)
			if err != nil || fresh.UID != pc.UID || fresh.Generation != pc.Generation || fresh.Status.CredentialVersion != version || fresh.Status.Identity == nil || *fresh.Status.Identity != *identity {
				return ErrProviderConfigNotReady
			}
			if !credential.current(ctx, r) {
				return ErrProviderConfigNotReady
			}
			return nil
		}
	}
	return resolved, nil
}

// IsDatabaseAllowed checks the identifier used in SQL. A reference supplies a
// quoted name while an inline database name can be a plain string.
func IsDatabaseAllowed(resolved *ResolvedProvider, database string) bool {
	spec := snowplanev1alpha1.ProviderConfigSpec{AllowedDatabases: resolved.AllowedDatabases}
	return spec.IsDatabaseAllowed(snowflake.ParseDatabaseNameFromFQN(database))
}

// IsSchemaAllowed checks the same exact database and schema names as the SQL
// builder. A reference to a schema in another database must never silently
// target a same-named schema in the requested database.
func IsSchemaAllowed(resolved *ResolvedProvider, database, schemaName string) bool {
	db := snowflake.ParseDatabaseNameFromFQN(database)
	parent, schema, qualified := snowflake.SplitSchemaIdentifier(schemaName)
	if qualified && parent != db {
		return false
	}
	spec := snowplanev1alpha1.ProviderConfigSpec{AllowedSchemas: resolved.AllowedSchemas}
	return spec.IsSchemaAllowed(db, schema)
}

// IsRefNamespaceAllowed checks a reference against the resolved provider policy.
func IsRefNamespaceAllowed(resolved *ResolvedProvider, sourceNamespace, targetNamespace string) bool {
	spec := snowplanev1alpha1.ProviderConfigSpec{AllowedRefNamespaces: resolved.AllowedRefNamespaces}
	return spec.IsRefNamespaceAllowed(sourceNamespace, targetNamespace)
}
