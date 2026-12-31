package reconciler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/circuitbreaker"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/drift"
	"github.com/hupe1980/snowplane/internal/metrics"
	"github.com/hupe1980/snowplane/internal/provider"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/sfretry"
	"github.com/hupe1980/snowplane/internal/sharding"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
	"github.com/hupe1980/snowplane/internal/utils/finalizers"
)

const (
	// DefaultRequeueInterval is the default periodic-resync interval.
	DefaultRequeueInterval = 5 * time.Minute

	// DefaultSnowflakeOpTimeout is the default per-operation timeout for
	// Snowflake CRUD calls (Observe, Create, Alter, Drop).
	DefaultSnowflakeOpTimeout = 60 * time.Second

	// DefaultReconcileTimeout is the maximum duration for a single Reconcile
	// call. This prevents a blocked reconcile goroutine from occupying a
	// worker indefinitely. The controller-runtime default is 10 minutes;
	// we tighten this to 5 minutes for faster failure detection.
	DefaultReconcileTimeout = 5 * time.Minute

	// StatusFieldOwner identifies status updates made by the reconciler.
	StatusFieldOwner = "snowplane-controller"
)

// GenericReconciler implements the shared Observe-Diff-Apply state machine.
// Resource-specific behaviour is delegated to the ResourceAdapter.
//
// Type parameters:
//   - T: the CRD type (e.g. *snowplanev1alpha1.Database)
//   - S: the Snowflake CRUD service interface (e.g. database.Service)
//   - D: the resource-specific observation detail type (e.g. *snowflake.DatabaseObservation)
type GenericReconciler[T ManagedResource, S any, D any] struct {
	Client         client.Client
	Factory        *clientfactory.ClientFactory
	Recorder       record.EventRecorder
	RateLimiter    *ratelimit.Limiter
	CircuitBreaker *circuitbreaker.Breaker
	Adapter        ResourceAdapter[T, S, D]
	GVK            schema.GroupVersionKind // set during SetupWithManager or manually in tests

	claims               *claimStore
	requeueOverride      time.Duration
	snowflakeOpTimeout   time.Duration       // 0 → DefaultSnowflakeOpTimeout
	reconcileTimeout     time.Duration       // 0 → DefaultReconcileTimeout
	maturity             string              // alpha, beta, stable (default: alpha)
	enableAlphaResources bool                // gate: register alpha controllers only when true
	disabled             bool                // explicit disable via --disable-controllers
	shardPredicate       predicate.Predicate // optional hash-based shard filter
}

// WithRequeueInterval overrides the default periodic-resync interval.
func (r *GenericReconciler[T, S, D]) WithRequeueInterval(d time.Duration) *GenericReconciler[T, S, D] {
	r.requeueOverride = d
	return r
}

// WithMaturity sets the maturity classification for this controller.
// Valid values are "alpha", "beta", and "stable". Defaults to "alpha".
func (r *GenericReconciler[T, S, D]) WithMaturity(m string) *GenericReconciler[T, S, D] {
	r.maturity = m
	return r
}

// WithAlphaEnabled controls whether alpha-maturity controllers are registered.
// When false, SetupWithManager will skip alpha controllers.
func (r *GenericReconciler[T, S, D]) WithAlphaEnabled(enabled bool) *GenericReconciler[T, S, D] {
	r.enableAlphaResources = enabled
	return r
}

// WithCircuitBreaker configures a per-provider circuit breaker for this
// controller. When set, the reconciler rejects calls to providers that have
// exceeded the failure threshold and records success/failure after each
// reconciliation.
func (r *GenericReconciler[T, S, D]) WithCircuitBreaker(cb *circuitbreaker.Breaker) *GenericReconciler[T, S, D] {
	r.CircuitBreaker = cb
	return r
}

// WithDisabled explicitly disables this controller. When true, SetupWithManager
// will skip registration regardless of maturity settings. This is used by the
// --disable-controllers flag for fine-grained per-controller control.
func (r *GenericReconciler[T, S, D]) WithDisabled(disabled bool) *GenericReconciler[T, S, D] {
	r.disabled = disabled
	return r
}

func (r *GenericReconciler[T, S, D]) getMaturity() string {
	if r.maturity != "" {
		return r.maturity
	}

	return snowplanev1alpha1.MaturityAlpha
}

// supportsCreateOrAlter returns true when the adapter implements
// CreateOrAlterSupporter and reports support, false otherwise.
func (r *GenericReconciler[T, S, D]) supportsCreateOrAlter() bool {
	if s, ok := r.Adapter.(CreateOrAlterSupporter); ok {
		return s.SupportsCreateOrAlter()
	}

	return false
}

// invokePostCreate calls the PostCreateHook if the adapter implements it.
func (r *GenericReconciler[T, S, D]) invokePostCreate(obj T) {
	if h, ok := r.Adapter.(PostCreateHook[T]); ok {
		h.PostCreate(obj)
	}
}

// invokePostUpdate calls the PostUpdateHook if the adapter implements it.
func (r *GenericReconciler[T, S, D]) invokePostUpdate(obj T, altered bool, alterOpts AlterOptions) {
	if h, ok := r.Adapter.(PostUpdateHook[T]); ok {
		h.PostUpdate(obj, altered, alterOpts)
	}
}

func (r *GenericReconciler[T, S, D]) getRequeueInterval() time.Duration {
	if r.requeueOverride > 0 {
		return r.requeueOverride
	}

	return DefaultRequeueInterval
}

func (r *GenericReconciler[T, S, D]) getSnowflakeOpTimeout() time.Duration {
	if r.snowflakeOpTimeout > 0 {
		return r.snowflakeOpTimeout
	}

	return DefaultSnowflakeOpTimeout
}

// WithSnowflakeOpTimeout overrides the per-operation timeout for Snowflake
// CRUD calls (Observe, Create, Alter, Drop).
func (r *GenericReconciler[T, S, D]) WithSnowflakeOpTimeout(d time.Duration) *GenericReconciler[T, S, D] {
	r.snowflakeOpTimeout = d
	return r
}

// WithReconcileTimeout overrides the overall reconcile timeout. This is the
// maximum time a single Reconcile call may take before the context is cancelled.
func (r *GenericReconciler[T, S, D]) WithReconcileTimeout(d time.Duration) *GenericReconciler[T, S, D] {
	r.reconcileTimeout = d
	return r
}

func (r *GenericReconciler[T, S, D]) getReconcileTimeout() time.Duration {
	if r.reconcileTimeout > 0 {
		return r.reconcileTimeout
	}

	return DefaultReconcileTimeout
}

// SetupWithManager registers the controller with the manager.
// Controllers that are explicitly disabled or alpha-maturity controllers with
// alpha not enabled are skipped.
func (r *GenericReconciler[T, S, D]) SetupWithManager(mgr ctrl.Manager, maxConcurrent int) error {
	if r.disabled {
		log.Log.Info("skipping disabled controller (--disable-controllers)",
			"controller", r.Adapter.ResourceName())
		return nil
	}

	maturity := r.getMaturity()
	if maturity == snowplanev1alpha1.MaturityAlpha && !r.enableAlphaResources {
		log.Log.Info("skipping alpha controller (--enable-alpha-resources not set)",
			"controller", r.Adapter.ResourceName(), "maturity", maturity)
		return nil
	}

	// Resolve the kind once for provider watches and ownership checks.
	if mgr == nil {
		return fmt.Errorf("manager must not be nil for %s", r.Adapter.ResourceName())
	}

	if r.claims == nil {
		return errors.New("register managed controllers with Setup and a protected claim namespace")
	}
	var err error

	r.GVK, err = apiutil.GVKForObject(r.Adapter.NewObject(), mgr.GetScheme())
	if err != nil {
		return fmt.Errorf("resolving GVK for %s: %w", r.Adapter.ResourceName(), err)
	}

	bldr := ctrl.NewControllerManagedBy(mgr).
		For(r.Adapter.NewObject(), builder.WithPredicates(sharding.Primary(DesiredStateChanged(r.Adapter.FinalizerName()), r.shardPredicate))).
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrent}).
		Named(r.Adapter.ResourceName())

	if err := refresolver.WatchProvider(mgr, bldr, r.GVK); err != nil {
		return err
	}

	// Let the adapter add resource-specific watches (e.g., Schema -> Database).
	if wc, ok := r.Adapter.(WatchConfigurer); ok {
		if fn := wc.SetupWatches(); fn != nil {
			setupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			if err := fn(setupCtx, mgr, bldr); err != nil {
				return fmt.Errorf("setting up watches for %s: %w", r.Adapter.ResourceName(), err)
			}
		}
	}

	return bldr.Complete(sharding.ForRequests(r.shardPredicate, r))
}

// Reconcile implements the shared reconciliation state machine.
func (r *GenericReconciler[T, S, D]) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, retErr error) {
	// Overall reconcile timeout guard — prevents a blocked reconcile
	// goroutine from occupying a worker indefinitely.
	ctx, reconcileCancel := context.WithTimeout(ctx, r.getReconcileTimeout())
	defer reconcileCancel()

	resName := r.Adapter.ResourceName()
	start := time.Now()

	// OpenTelemetry: wrap the entire reconcile in a span.
	ctx, span := otel.Tracer("snowplane").Start(ctx, "Reconcile/"+resName,
		trace.WithAttributes(
			attribute.String("snowplane.resource.type", resName),
			attribute.String("k8s.namespace", req.Namespace),
			attribute.String("k8s.name", req.Name),
		),
	)
	defer func() {
		if retErr != nil {
			span.RecordError(retErr)
			span.SetStatus(codes.Error, retErr.Error())
		} else {
			span.SetStatus(codes.Ok, "")
		}
		span.End()
	}()

	var providerName string       // populated after provider resolution, used in defer
	var snowflakeOpAttempted bool // true once an actual Snowflake I/O call is made

	obj := r.Adapter.NewObject()

	defer func() {
		metrics.ReconcileDuration.With(prometheus.Labels{"controller": resName}).Observe(time.Since(start).Seconds())

		reconcileResult := "success"
		if retErr != nil {
			reconcileResult = "error"
		} else if conditions.IsTerminal(obj) {
			reconcileResult = "terminal"
		} else if obj.GetPaused() {
			reconcileResult = "paused"
		}

		metrics.RecordReconcile(resName, reconcileResult)

		// Only update circuit breaker when a Snowflake operation was actually
		// attempted.  Validation-only or adoption-only paths should not
		// inflate the success count and dilute the breaker's accuracy.
		if r.CircuitBreaker != nil && providerName != "" {
			if !snowflakeOpAttempted {
				r.CircuitBreaker.CancelProbe(providerName)
			} else if retErr != nil {
				r.CircuitBreaker.RecordFailure(providerName)
			} else {
				r.CircuitBreaker.RecordSuccess(providerName)
			}
		}
	}()

	logger := log.FromContext(ctx)

	if err := r.Client.Get(ctx, req.NamespacedName, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, err
	}

	deleting := !obj.GetDeletionTimestamp().IsZero()
	if deleting {
		if handled, err := r.finalizeLocally(ctx, obj); handled {
			return ctrl.Result{}, err
		}
	}

	if r.retentionOnly() && (obj.GetDeletionPolicy() != snowplanev1alpha1.DeletionPolicyOrphan || snowplanev1alpha1.IsForceDestroy(obj.GetAnnotations())) {
		return ctrl.Result{}, r.requireRetention(ctx, obj)
	}
	mode := operationFor(obj)
	if mode == unknownOperation || (mode == observationOnly && !obj.GetManagementPolicies().IsObserveOnly()) {
		const msg = "This resource type has no approved write path. Use a supported observation policy or retain it with Orphan"
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonTerminalError, msg)
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonTerminalError, msg)
		return ctrl.Result{}, r.patchStatus(ctx, obj)
	}
	// Do not retain a stale comparison or authority after a failed lookup.
	obj.GetCommonStatus().Comparison = nil
	obj.GetCommonStatus().Source = nil
	// Paused resources skip all Snowflake operations.
	if obj.GetPaused() {
		logger.Info("reconciliation paused", "name", obj.GetName(), resName, obj.GetSpecName())
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonReconcilePaused,
			"Reconciliation is paused via spec.paused — no Snowflake operations will be performed")
		r.Recorder.Event(obj, corev1.EventTypeNormal, snowplanev1alpha1.ReasonReconcilePaused,
			fmt.Sprintf("%s %q reconciliation paused", resName, obj.GetSpecName()))
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, nil
	}

	logger.Info("reconciling "+resName, "name", obj.GetName(), resName, obj.GetSpecName())

	// Warn on ambiguous boolean annotation values (e.g. "True" instead of "true").
	for _, w := range snowplanev1alpha1.AmbiguousBoolAnnotations(obj.GetAnnotations()) {
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonValidationFailed, w)
	}

	// Use uncached policy and credentials for the production write path.
	var reader client.Reader = r.Client
	if r.claims != nil {
		reader = r.claims.reader
	}
	resolved, err := provider.ResolveClient(ctx, reader, r.Factory, obj, obj.GetProviderRef(), obj.GetNamespace(), r.RateLimiter, r.CircuitBreaker, resName)
	if err != nil {
		if deleting {
			const msg = "Cleanup pending. Restore provider access or set " + snowplanev1alpha1.AnnotationAbandonOnDelete + "=true to retain the object"
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDeleteBlocked, msg)
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonDeleteBlocked, msg)
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonDeleteBlocked, msg)
			r.bestEffortPatchStatus(ctx, obj)
			return ctrl.Result{}, err
		}
		if ready := conditions.Get(obj, snowplanev1alpha1.TypeReady); ready != nil {
			conditions.SetNotSynced(obj, ready.Reason, ready.Message)
		}
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, err
	}

	if r.claims != nil && resolved.Source == nil {
		const msg = "Provider has no verified session identity. Check the ProviderConfig and connection"
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyNotReady, msg)
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonDependencyNotReady, msg)
		return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, r.patchStatus(ctx, obj)
	}
	sfClient := resolved.Client
	providerName = resolved.CacheKey

	// Enrich logger with provider metadata for multi-account log correlation.
	logger = logger.WithValues("provider", resolved.Name, "account", resolved.Account)

	// Resolve dependencies within the measured provider account.
	if resolved.Source != nil {
		resolved.Source.ResourceUID = string(obj.GetUID())
		ctx = refresolver.WithBoundary(ctx, reader, resolved.Source.ProviderIdentity, resolved.ParentUID, resolved.Revalidate)
	}
	ctx = refresolver.WithAllowedRefNamespaces(ctx, resolved.AllowedRefNamespaces)
	// Resource-specific pre-reconcile hook (e.g. Schema resolves databaseRef).
	if pr, ok := r.Adapter.(PreReconciler[T]); ok {
		if err := pr.PreReconcile(ctx, obj); err != nil {
			logger.Info("pre-reconcile failed, will retry", "error", err)
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyNotReady, fmt.Sprintf("pre-reconcile failed: %v", err))
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonDependencyNotReady, err.Error())
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonDependencyNotReady,
				fmt.Sprintf("Pre-reconcile failed for %s %q: %v", resName, obj.GetSpecName(), err))
			r.bestEffortPatchStatus(ctx, obj)
			// Return the error to controller-runtime for exponential backoff
			// instead of a fixed 10s requeue interval.
			return ctrl.Result{}, err
		}
	}

	// Enforce AllowedDatabases / AllowedSchemas restrictions from the ProviderConfig.
	// Only runs for resources that implement ScopedResource (schema-scoped CRDs).
	// Scope violations are terminal: the ProviderConfig allowlist is static config,
	// so retrying is pointless. When the ProviderConfig is updated, its controller
	// re-enqueues all dependent CRs automatically via the field indexer.
	if scoped, ok := any(obj).(ScopedResource); ok {
		if dbName := scoped.GetScopeDatabaseName(); dbName != "" {
			if !provider.IsDatabaseAllowed(resolved, dbName) {
				msg := fmt.Sprintf("database %q is not allowed by ProviderConfig %q", dbName, resolved.Name)
				conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDatabaseNotAllowed, msg)
				conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonDatabaseNotAllowed, msg)
				r.bestEffortPatchStatus(ctx, obj)

				// Terminal: no retry — ProviderConfig change re-enqueues dependents.
				return ctrl.Result{}, nil
			}

			if schemaName := scoped.GetScopeSchemaName(); schemaName != "" {
				if !provider.IsSchemaAllowed(resolved, dbName, schemaName) {
					msg := fmt.Sprintf("schema %q.%q is not allowed by ProviderConfig %q", dbName, schemaName, resolved.Name)
					conditions.SetNotReady(obj, snowplanev1alpha1.ReasonSchemaNotAllowed, msg)
					conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonSchemaNotAllowed, msg)
					r.bestEffortPatchStatus(ctx, obj)

					// Terminal: no retry — ProviderConfig change re-enqueues dependents.
					return ctrl.Result{}, nil
				}
			}
		}
	}

	svc, cleanup, err := r.Adapter.ServiceFromClient(ctx, sfClient, resolved.UseRole)
	if err != nil {
		terminal := conditions.SetConditionFromError(obj, err)
		r.bestEffortPatchStatus(ctx, obj)

		if terminal {
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonTerminalError,
				fmt.Sprintf("Terminal error setting up service client for %s %q: %v", resName, obj.GetSpecName(), err))

			return ctrl.Result{}, nil // Terminal — do not requeue; conditions already set.
		}

		return ctrl.Result{}, err
	}

	if cleanup != nil {
		defer cleanup(ctx)
	}

	if !deleting {
		if err := r.runPreFlightChecks(ctx, logger, sfClient, obj); err != nil {
			metrics.RecordPreflightFailure(resName, snowplanev1alpha1.ReasonDependencyNotReady)
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonDependencyNotReady,
				fmt.Sprintf("pre-flight check failed: %v", err))
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonDependencyNotReady, err.Error())
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonDependencyNotReady,
				fmt.Sprintf("Pre-flight check failed for %s %q: %v", resName, obj.GetSpecName(), err))
			r.bestEffortPatchStatus(ctx, obj)

			return ctrl.Result{}, err
		}

	}

	id, err := r.Adapter.BuildIdentifier(obj)
	if err != nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonTerminalError,
			fmt.Sprintf("Failed to build identifier for %s %q: %s", resName, obj.GetSpecName(), err.Error()))
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, nil // Terminal — BuildIdentifier failure is deterministic.
	}

	target := snowplanev1alpha1.ResourceBinding{
		Account: resolved.Account, Region: resolved.Region, Identifier: id.String(), OwnerUID: string(obj.GetUID()), AttemptGeneration: obj.GetGeneration(),
	}
	if resolved.Source != nil {
		target.ProviderUID = resolved.Source.ProviderUID
	}
	binding := obj.GetCommonStatus().Binding
	if binding != nil && (binding.ProviderUID != target.ProviderUID || binding.Account != target.Account || binding.Region != target.Region || binding.Identifier != target.Identifier) {
		const msg = "Resolved target differs from status.binding. Restore the original provider and identifier or orphan the old target before replacing this resource"
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonConflictDetected, msg)
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonConflictDetected, msg)
		return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, r.patchStatus(ctx, obj)
	}
	if binding != nil {
		if binding.OwnerUID != string(obj.GetUID()) || (binding.Origin != "Adopt" && binding.Origin != "Create") {
			return r.hold(ctx, obj)
		}
		switch binding.Phase {
		case snowplanev1alpha1.BindingRetained:
			if err := r.releaseClaim(ctx, obj); err != nil {
				return ctrl.Result{}, err
			}
			obj.GetCommonStatus().Binding = nil
			return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, obj)
		case snowplanev1alpha1.BindingExecuting, snowplanev1alpha1.BindingReverting:
			return r.uncertainWrite(ctx, obj)
		case snowplanev1alpha1.BindingHeld:
			return r.hold(ctx, obj)
		case snowplanev1alpha1.BindingManaged:
		case snowplanev1alpha1.BindingCreated, snowplanev1alpha1.BindingVerifying:
			if binding.AttemptGeneration != obj.GetGeneration() || (binding.PendingSince != nil && time.Since(binding.PendingSince.Time) > 5*time.Minute) {
				return r.hold(ctx, obj)
			}
		default:
			return r.uncertainWrite(ctx, obj)
		}
	}
	if deleting {
		snowflakeOpAttempted = true
		return r.reconcileDelete(ctx, obj, svc, id)
	}

	// Snapshot after resolving references. Only persist deliberate changes,
	// never transient values inserted by the adapter.
	statusBase := obj.DeepCopyObject().(T)
	if finalizers.Add(obj, r.Adapter.FinalizerName()) {
		patch := client.MergeFromWithOptions(statusBase, client.MergeFromWithOptimisticLock{})
		if err := r.Client.Patch(ctx, obj, patch); err != nil {
			return ctrl.Result{}, fmt.Errorf("adding finalizer: %w", err)
		}

		// The primary watch resumes work once it sees this finalizer.
		return ctrl.Result{}, nil
	}

	// Defense-in-depth: validate spec beyond what CEL rules enforce.
	if err := obj.ValidateSpec(); err != nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonValidationFailed, err.Error())
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonValidationFailed, err.Error())
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonValidationFailed, err.Error())
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, nil // Terminal - do not requeue.
	}

	// Check immutable field violations.
	if err := r.Adapter.ValidateImmutableFields(ctx, obj); err != nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonImmutableField, err.Error())
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonImmutableField, err.Error())
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonImmutableField, err.Error())
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, nil // Terminal — do not requeue.
	}

	// Audit trail: emit a warning event when force-new is active.
	if snowplanev1alpha1.IsForceNew(obj.GetAnnotations()) {
		logger.Info("force-new annotation active, immutable field validation bypassed", "resource", resName)
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonForceNewActive,
			fmt.Sprintf("force-new annotation active on %s %q — adapter immutable field validation bypassed", resName, obj.GetSpecName()))
	}

	obj.GetCommonStatus().Source = resolved.Source
	// Observe current Snowflake state.
	opCtx, cancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
	defer cancel()

	var obs *Observation[D]

	logger.V(1).Info("observing current Snowflake state", "resource", resName, "name", obj.GetSpecName())

	snowflakeOpAttempted = true

	if err := metrics.ObserveSnowflakeOp(resName, "observe", func() error {
		return sfretry.Do(opCtx, sfretry.DefaultOptions(), func() error {
			var e error
			obs, e = r.Adapter.Observe(opCtx, svc, id)
			return e
		})
	}); err != nil {
		err = r.publicFailure(err)
		if binding != nil && errors.Is(err, snowflake.ErrInconclusiveObservation) {
			return r.hold(ctx, obj)
		}
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonReconcileError, fmt.Sprintf("failed to observe %s: %v", resName, err))
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonReconcileError, err.Error())
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonReconcileError, fmt.Sprintf("Failed to observe %s %q: %v", resName, obj.GetSpecName(), err))
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, err
	}

	// Guard against nil observation — adapters must return a non-nil Observation
	// even when the resource doesn't exist (Exists=false).
	if obs == nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonReconcileError, fmt.Sprintf("observe returned nil for %s", resName))
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonReconcileError, "observe returned nil observation")
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, fmt.Errorf("adapter %s.Observe returned nil observation", resName)
	}

	comparison := r.compare(obj, obs)
	// ObserveOnly — read Snowflake state and populate status but never
	// issue CREATE, ALTER, or DROP statements.
	if obj.GetManagementPolicies().IsObserveOnly() {
		if _, claimed := obj.GetLabels()[snowplanev1alpha1.LabelExternalNameHash]; claimed {
			delete(obj.GetLabels(), snowplanev1alpha1.LabelExternalNameHash)
			if err := r.patchMetadata(ctx, obj, statusBase); err != nil {
				return ctrl.Result{}, err
			}
		}
		if err := r.releaseClaim(ctx, obj); err != nil {
			return ctrl.Result{}, err
		}
		obj.GetCommonStatus().Binding = nil
		return r.reconcileObserveOnly(ctx, obj, resName, obs)
	}

	if binding != nil && (binding.Phase == snowplanev1alpha1.BindingCreated || binding.Phase == snowplanev1alpha1.BindingVerifying) {
		if !obs.Exists || (comparison != nil && comparison.Outcome != drift.Match) {
			return r.waiting(ctx, obj)
		}
		if binding.Phase == snowplanev1alpha1.BindingVerifying {
			binding.Phase = snowplanev1alpha1.BindingManaged
			binding.PendingSince = nil
			binding.VerificationReads = 0
		}
	}
	if comparison != nil && (comparison.Outcome == drift.Conflict || comparison.Outcome == drift.Incomplete) {
		return r.waiting(ctx, obj)
	}
	// A positive acknowledgement survives failed observation. Never send
	// another create while we are still waiting for that object to appear.
	if binding != nil && binding.Phase == snowplanev1alpha1.BindingCreated {
		if !obs.Exists {
			return ctrl.Result{}, fmt.Errorf("awaiting visibility of created %s", resName)
		}
		return r.reconcilePostCrashCreate(ctx, obj, statusBase, obs)
	}
	if !obs.Exists {
		if binding != nil {
			return r.hold(ctx, obj)
		}
		if getAdoptionPolicy(obj) == snowplanev1alpha1.AdoptionPolicyTypeAdopt {
			const msg = "Existing target is not visible. Check its exact name, account and role privileges. Adoption never creates an object"
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonAdoptionTargetMissing, msg)
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonAdoptionTargetMissing, msg)
			return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, r.patchStatus(ctx, obj)
		}
		return r.reconcileCreate(ctx, obj, statusBase, svc, id, target)
	}
	if binding == nil {
		return r.reconcileAdoptOrReject(ctx, obj, statusBase, obs, target)
	}

	return r.reconcileUpdate(ctx, obj, svc, id, obs)
}

// runPreFlightChecks checks raw parent names before observation. Reference
// resolution checks readiness separately. An inconclusive lookup leaves the
// authoritative check to the adapter.
func (r *GenericReconciler[T, S, D]) runPreFlightChecks(ctx context.Context, logger logr.Logger, sfClient clientfactory.SnowflakeClient, obj T) error {
	if scoped, ok := any(obj).(ScopedResource); ok {
		if err := refresolver.PreFlightCheckDatabaseExists(ctx, sfClient, scoped.GetSpecDatabaseRef(), scoped.GetSpecDatabaseName()); err != nil {
			if errors.Is(err, refresolver.ErrDatabaseNotFound) {
				logger.Info("pre-flight database check failed", "error", err)
				return err
			}

			logger.V(1).Info("pre-flight database check skipped (non-definitive error)", "error", err)
		}

		if scoped.GetSpecSchemaName() != nil {
			dbName := ""
			if n := scoped.GetSpecDatabaseName(); n != nil {
				dbName = *n
			}

			if err := refresolver.PreFlightCheckSchemaExists(ctx, sfClient, dbName, scoped.GetSpecSchemaRef(), scoped.GetSpecSchemaName()); err != nil {
				if errors.Is(err, refresolver.ErrSchemaNotFound) {
					logger.Info("pre-flight schema check failed", "error", err)
					return err
				}

				logger.V(1).Info("pre-flight schema check skipped (non-definitive error)", "error", err)
			}
		}
	}

	// Adapter-specific pre-flight checks (non-standard requirements).
	if pfc, ok := r.Adapter.(PreFlightChecker[T]); ok {
		if err := pfc.PreFlightCheck(ctx, sfClient, obj); err != nil {
			logger.Info("adapter pre-flight check failed", "error", err)
			return err
		}
	}

	return nil
}

func (r *GenericReconciler[T, S, D]) reconcileCreate(ctx context.Context, obj T, statusBase T, svc S, id Identifier, target snowplanev1alpha1.ResourceBinding) (ctrl.Result, error) {
	resName := r.Adapter.ResourceName()
	logger := log.FromContext(ctx)

	ctx, span := otel.Tracer("snowplane").Start(ctx, "Create/"+resName)
	defer span.End()

	logger.Info("creating "+resName+" in Snowflake", resName, obj.GetSpecName())

	if allowed, err := r.checkWrite(ctx, obj, id); !allowed {
		return ctrl.Result{}, err
	}
	hash := ComputeExternalNameHash(target.Identifier)
	setExternalNameLabel(obj, hash)
	if err := r.patchMetadata(ctx, obj, statusBase); err != nil {
		return ctrl.Result{}, err
	}
	target.Origin = "Create"
	target.Phase = snowplanev1alpha1.BindingExecuting
	obj.GetCommonStatus().Binding = &target
	conditions.SetNotReady(obj, snowplanev1alpha1.ReasonCreating, "Awaiting acknowledgement of exclusive creation")
	conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonCreating, "Creation pending")
	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}
	opCtx, cancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
	defer cancel()
	if ok, err := r.reserve(ctx, obj, &target); !ok || err != nil {
		return ctrl.Result{}, err
	}
	// Full-definition management is an update option only. Never change the
	// persisted spec or let a fallback upsert acquire a pre-existing object.
	if err := r.executeSnowflakeOp(ctx, obj, "create", "create", func() error {
		original := obj.GetManagementPolicies().CreateOrAlter
		defer obj.SetCreateOrAlter(original)
		disabled := false
		obj.SetCreateOrAlter(&disabled)
		return r.Adapter.Create(opCtx, svc, obj, id)
	}); err != nil {
		if snowflake.IsTerminalError(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Commit the acknowledgement, including adapter state such as the SQL
	// execute hash. A crash before this write leaves a fenced SQL operation.
	now := metav1.Now()
	target.PendingSince = &now
	target.Phase = snowplanev1alpha1.BindingCreated
	obj.GetCommonStatus().Binding = &target
	conditions.SetNotReady(obj, snowplanev1alpha1.ReasonCreating, "Awaiting observation after create")
	conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonCreating, "Awaiting observation after create")
	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}
	// Rebuild the identifier to include state produced by Create.
	id, err := r.Adapter.BuildIdentifier(obj)
	if err != nil {
		return ctrl.Result{}, err
	}
	verifyCtx, verifyCancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
	defer verifyCancel()
	var postObs *Observation[D]

	if err := sfretry.Do(verifyCtx, sfretry.DefaultOptions(), func() error {
		var e error
		postObs, e = r.Adapter.Observe(verifyCtx, svc, id)
		return e
	}); err != nil || postObs == nil || !postObs.Exists {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonCreating, resName+" created but not yet observable")
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonCreating, "awaiting post-create verification")

		r.bestEffortPatchStatus(ctx, obj)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("post-create observe: %w", r.publicFailure(err))
		}

		return ctrl.Result{}, fmt.Errorf("post-create observe: %s created but not yet observable", resName)
	}

	if cmp := r.compare(obj, postObs); cmp != nil && cmp.Outcome != drift.Match {
		return r.waiting(ctx, obj)
	}
	r.Adapter.ApplyObservation(obj, postObs)
	conditions.ClearDriftDetected(obj)
	conditions.SetReady(obj, resName+" created successfully")
	conditions.SetSynced(obj, "Reconciliation complete")
	obj.SetObservedGeneration(obj.GetGeneration())

	if err := r.finalizeSpec(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	// Resource-specific post-create hook (e.g. User password hash tracking).
	r.invokePostCreate(obj)

	r.Recorder.Event(obj, corev1.EventTypeNormal, snowplanev1alpha1.ReasonCreating, fmt.Sprintf("%s %q created", resName, obj.GetSpecName()))

	obj.GetCommonStatus().Binding.PendingSince = nil
	obj.GetCommonStatus().Binding.Phase = snowplanev1alpha1.BindingManaged
	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
}

func (r *GenericReconciler[T, S, D]) reconcileUpdate(ctx context.Context, obj T, svc S, id Identifier, obs *Observation[D]) (ctrl.Result, error) {
	resName := r.Adapter.ResourceName()
	logger := log.FromContext(ctx)

	ctx, span := otel.Tracer("snowplane").Start(ctx, "Update/"+resName)
	defer span.End()

	// Fresh timeout ensures ALTER gets the full budget, independent of
	// how much time the preceding Observe consumed.
	opCtx, cancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
	defer cancel()

	r.Adapter.ApplyObservation(obj, obs)

	// Always compute diff - enables drift correction even without spec changes.
	alterOpts, err := r.Adapter.BuildAlterOptions(ctx, obj, id, obs)
	if err != nil {
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, nil // Terminal — do not requeue; conditions already set.
	}

	cmp := obj.GetCommonStatus().Comparison
	if cmp != nil && (cmp.Outcome == drift.Change) != (alterOpts != nil && alterOpts.HasChanges()) {
		cmp.Outcome = drift.Incomplete
		return r.waiting(ctx, obj)
	}
	altered := false

	if alterOpts != nil && alterOpts.HasChanges() {
		currentHash, hashErr := obj.ComputeSpecHash()
		if hashErr != nil {
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonTerminalError, hashErr.Error())
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonTerminalError, hashErr.Error())
			r.bestEffortPatchStatus(ctx, obj)

			return ctrl.Result{}, nil // Terminal — do not requeue; hash computation is deterministic.
		}

		isDrift := obj.GetLastAppliedSpecHash() != "" && obj.GetLastAppliedSpecHash() == currentHash

		if isDrift {
			// Only compute field-level diffs when changes are from external drift.
			driftResult := r.Adapter.DetectDrift(obj, obs)
			summary := driftResult.SafeSummary()
			logger.Info("drift detected", resName, obj.GetSpecName(), "summary", summary)
			conditions.SetDriftDetected(obj, summary)
			metrics.RecordDriftDetected(resName)
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonDriftDetected, fmt.Sprintf("Drift detected on %s %q: %s", resName, obj.GetSpecName(), summary))

			// Immutable field violations cannot be fixed via ALTER.
			// Emit a distinct event and skip correction when only immutable fields drifted.
			if driftResult.HasImmutableViolation {
				r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonImmutableField,
					fmt.Sprintf("Immutable field(s) changed externally on %s %q — manual intervention required: %s",
						resName, obj.GetSpecName(), driftResult.ImmutableSummary()))

				if !driftResult.HasDrift {
					// Only immutable drift — ALTER would be a no-op, skip it.
					logger.Info("immutable-only drift, skipping correction", resName, obj.GetSpecName())
					conditions.SetReady(obj, resName+" is ready (immutable drift detected, manual intervention required)")
					conditions.SetSynced(obj, "Immutable field drift detected — cannot auto-correct")
					obj.SetObservedGeneration(obj.GetGeneration())

					if err := r.finalizeSpec(ctx, obj); err != nil {
						return ctrl.Result{}, err
					}

					if err := r.patchStatus(ctx, obj); err != nil {
						return ctrl.Result{}, err
					}

					return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
				}

				// Mixed drift: immutable + mutable — proceed with ALTER for mutable fields only.
				logger.Info("mixed drift (immutable + mutable), correcting mutable fields only", resName, obj.GetSpecName())
			}
		} else {
			logger.Info("spec changed, applying diff", resName, obj.GetSpecName())
		}

		// Detect-only drift policy: skip the alter and requeue.
		detectOnly := obj.GetManagementPolicies().IsDetectOnly()
		if isDrift && detectOnly {
			logger.Info("detect-only drift policy, skipping correction", resName, obj.GetSpecName())

			conditions.SetReady(obj, resName+" is ready (drift detected, detect-only policy)")
			conditions.SetSynced(obj, "Drift detected but not corrected (detect-only)")
			obj.SetObservedGeneration(obj.GetGeneration())

			if err := r.finalizeSpec(ctx, obj); err != nil {
				return ctrl.Result{}, err
			}

			if err := r.patchStatus(ctx, obj); err != nil {
				return ctrl.Result{}, err
			}

			return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
		}

		if err := r.beginManagedWrite(ctx, obj, snowplanev1alpha1.BindingExecuting); err != nil {
			if errors.Is(err, errClaimConflict) {
				return r.hold(ctx, obj)
			}
			return ctrl.Result{}, err
		}
		// Use CREATE OR ALTER when enabled and the adapter supports it,
		// otherwise fall through to the standard ALTER path.
		useCoA := cmp == nil && r.supportsCreateOrAlter() && r.isCreateOrAlter(obj)

		if useCoA {
			logger.Info("using CREATE OR ALTER (Snowflake preview feature)", "resource", resName, "name", obj.GetSpecName(), "isDrift", isDrift)

			if err := r.executeSnowflakeOp(ctx, obj, "create_or_alter", "CREATE OR ALTER", func() error {
				return r.Adapter.Create(opCtx, svc, obj, id)
			}); err != nil {
				// A failed full definition may already have changed the object.
				// Keep the durable attempt for review. Never send a second DDL.
				if snowflake.IsTerminalError(err) {
					return ctrl.Result{}, nil
				}
				return ctrl.Result{}, err
			}
		} else {
			// Warn when createOrAlter is explicitly enabled on an unsupported resource type.
			if !r.supportsCreateOrAlter() && obj.GetManagementPolicies().CreateOrAlter != nil && *obj.GetManagementPolicies().CreateOrAlter {
				logger.Info("spec.managementPolicies.createOrAlter ignored: not supported for resource type", "resource", resName)
				r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonUnsupportedAnnotation,
					fmt.Sprintf("spec.managementPolicies.createOrAlter is not supported for %s, using ALTER", resName))
			}

			logger.V(1).Info("executing Snowflake ALTER", "resource", resName, "name", obj.GetSpecName(), "isDrift", isDrift)

			if err := r.executeSnowflakeOp(ctx, obj, "alter", "alter", func() error {
				return r.Adapter.Alter(opCtx, svc, alterOpts)
			}); err != nil {
				if snowflake.IsTerminalError(err) {
					return ctrl.Result{}, nil // Terminal — do not requeue; conditions already set.
				}

				return ctrl.Result{}, err
			}
		}

		altered = true
		if cmp != nil {
			if err := r.markWrite(ctx, obj, snowplanev1alpha1.BindingVerifying); err != nil {
				return ctrl.Result{}, err
			}
		}
		verifyCtx, cancel := context.WithTimeout(ctx, r.getSnowflakeOpTimeout())
		defer cancel()
		var reObs *Observation[D]
		err := sfretry.Do(verifyCtx, sfretry.DefaultOptions(), func() error {
			var e error
			reObs, e = r.Adapter.Observe(verifyCtx, svc, id)
			return e
		})
		if err != nil || reObs == nil || !reObs.Exists {
			if err == nil {
				err = fmt.Errorf("%s is no longer visible", resName)
			}
			err = r.publicFailure(err)
			msg := fmt.Sprintf("post-alter observation failed: %v", err)
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonReconcileError, msg)
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonReconcileError, msg)
			r.bestEffortPatchStatus(ctx, obj)
			return ctrl.Result{}, fmt.Errorf("verifying %s update: %w", resName, err)
		}
		if cmp != nil {
			result := r.compare(obj, reObs)
			if result == nil || result.Outcome != drift.Match {
				return r.waiting(ctx, obj)
			}
		}
		b := obj.GetCommonStatus().Binding
		b.Phase = snowplanev1alpha1.BindingManaged
		b.PendingSince = nil
		b.VerificationReads = 0
		r.Adapter.ApplyObservation(obj, reObs)

		// Emit event after successful alter.
		if isDrift {
			r.Recorder.Event(obj, corev1.EventTypeNormal, snowplanev1alpha1.ReasonDriftCorrected, fmt.Sprintf("Drift corrected on %s %q", resName, obj.GetSpecName()))
		} else {
			r.Recorder.Event(obj, corev1.EventTypeNormal, snowplanev1alpha1.ReasonReconcileSuccess, fmt.Sprintf("%s %q updated", resName, obj.GetSpecName()))
		}
	}

	conditions.ClearDriftDetected(obj)

	conditions.SetReady(obj, resName+" is ready")
	conditions.SetSynced(obj, "Reconciliation complete")
	obj.SetObservedGeneration(obj.GetGeneration())

	if err := r.finalizeSpec(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	// Resource-specific post-update hook — pass alterOpts so adapters can
	// read per-reconciliation values (e.g. password hash) without storing
	// mutable state on the shared adapter struct.
	r.invokePostUpdate(obj, altered, alterOpts)

	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
}

// reconcilePostCrashCreate completes an acknowledged write after a restart.
func (r *GenericReconciler[T, S, D]) reconcilePostCrashCreate(ctx context.Context, obj T, statusBase T, obs *Observation[D]) (ctrl.Result, error) {
	resName := r.Adapter.ResourceName()
	logger := log.FromContext(ctx)
	logger.Info("completing post-crash create setup", resName, obj.GetSpecName())

	r.Adapter.ApplyObservation(obj, obs)
	conditions.ClearDriftDetected(obj)

	// Recover adapter bookkeeping without expanding field-managed intent.
	r.checkLateInit(obj, obs, logger, resName)

	if err := r.patchMetadata(ctx, obj, statusBase); err != nil {
		return ctrl.Result{}, err
	}
	conditions.SetReady(obj, resName+" created successfully (recovered)")
	conditions.SetSynced(obj, "Reconciliation complete")
	obj.SetObservedGeneration(obj.GetGeneration())

	if err := r.finalizeSpec(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	r.invokePostCreate(obj)

	r.Recorder.Event(obj, corev1.EventTypeNormal, snowplanev1alpha1.ReasonCreating,
		fmt.Sprintf("%s %q create recovered after restart", resName, obj.GetSpecName()))

	obj.GetCommonStatus().Binding.PendingSince = nil
	obj.GetCommonStatus().Binding.Phase = snowplanev1alpha1.BindingManaged
	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
}

// reconcileAdoptOrReject handles the first reconciliation when the Snowflake
// resource already exists. Without adoptionPolicy=adopt, this is a Terminal
// error. With adopt, the reconciler takes over management.
func (r *GenericReconciler[T, S, D]) reconcileAdoptOrReject(ctx context.Context, obj T, statusBase T, obs *Observation[D], target snowplanev1alpha1.ResourceBinding) (ctrl.Result, error) {
	resName := r.Adapter.ResourceName()
	logger := log.FromContext(ctx)

	policy := getAdoptionPolicy(obj)

	if policy != snowplanev1alpha1.AdoptionPolicyTypeAdopt {
		// Resource exists but adoption is not requested → Terminal error.
		msg := fmt.Sprintf("%s %q already exists in Snowflake; set spec.managementPolicies.adoptionPolicy to %q to adopt",
			resName, obj.GetSpecName(),
			snowplanev1alpha1.AdoptionPolicyTypeAdopt)
		logger.Info("resource already exists, adoption not requested", resName, obj.GetSpecName())
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonResourceExists, msg)
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonResourceExists, msg)
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonResourceExists, msg)
		metrics.RecordAdoptionRejected(resName)
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{}, nil // Terminal — do not requeue.
	}

	// Adoption flow: take over management of the existing resource.
	logger.Info("adopting existing "+resName, resName, obj.GetSpecName())

	hash := ComputeExternalNameHash(target.Identifier)

	// Persist the protected target before reserving it. On a crash local
	// retention can release a reservation even if adoption never finished.
	if r.claims != nil {
		target.Origin = "Adopt"
		target.Phase = snowplanev1alpha1.BindingExecuting
		obj.GetCommonStatus().Binding = &target
		if err := r.patchStatus(ctx, obj); err != nil {
			return ctrl.Result{}, err
		}
		if ok, err := r.reserve(ctx, obj, &target); !ok || err != nil {
			return ctrl.Result{}, err
		}
		statusBase.SetResourceVersion(obj.GetResourceVersion())
	}
	// The label is for lookup. Only the protected reservation grants exclusivity.
	setExternalNameLabel(obj, hash)

	r.Adapter.ApplyObservation(obj, obs)
	conditions.ClearDriftDetected(obj)

	// Adapters without a field comparison may initialize omitted values.
	r.checkLateInit(obj, obs, logger, resName)

	if err := r.patchMetadata(ctx, obj, statusBase); err != nil {
		return ctrl.Result{}, err
	}
	if cmp := obj.GetCommonStatus().Comparison; cmp != nil && cmp.Outcome == drift.Change {
		target.Origin = "Adopt"
		target.Phase = snowplanev1alpha1.BindingManaged
		obj.GetCommonStatus().Binding = &target
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonAdopted, "Adopted, awaiting reconciliation of changed fields")
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonAdopted, "Pending changes")
		return ctrl.Result{RequeueAfter: time.Second}, r.patchStatus(ctx, obj)
	}
	conditions.SetReady(obj, resName+" adopted successfully")
	conditions.SetSynced(obj, "Reconciliation complete")
	obj.SetObservedGeneration(obj.GetGeneration())

	if err := r.finalizeSpec(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	r.invokePostCreate(obj)

	r.Recorder.Event(obj, corev1.EventTypeNormal, snowplanev1alpha1.ReasonAdopted, fmt.Sprintf("%s %q adopted from existing Snowflake resource", resName, obj.GetSpecName()))
	metrics.RecordAdoption(resName)

	target.Origin = "Adopt"
	target.Phase = snowplanev1alpha1.BindingManaged
	obj.GetCommonStatus().Binding = &target
	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
}

// getAdoptionPolicy returns the adoption policy for the object.
// Reads from spec.managementPolicies.adoptionPolicy.
// Defaults to "fail-if-exists" when not set.
func getAdoptionPolicy[T ManagedResource](obj T) snowplanev1alpha1.AdoptionPolicy {
	if p := obj.GetManagementPolicies().AdoptionPolicy; p != "" {
		return p
	}

	return snowplanev1alpha1.AdoptionPolicyTypeFailIfExists
}

// reconcileObserveOnly handles the observe-only management policy. It reads
// the Snowflake resource state and populates the CR status without issuing
// any CREATE, ALTER, or DROP statements.
func (r *GenericReconciler[T, S, D]) reconcileObserveOnly(ctx context.Context, obj T, resName string, obs *Observation[D]) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	if !obs.Exists {
		logger.Info("observe-only: resource does not exist in Snowflake", "resource", resName, "name", obj.GetSpecName())
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonObserveOnly,
			fmt.Sprintf("%s %q does not exist in Snowflake (observe-only — no CREATE will be issued)", resName, obj.GetSpecName()))
		conditions.SetSynced(obj, "Observe-only mode active — resource not found")
		r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonObserveOnly,
			fmt.Sprintf("Observe-only: %s %q not found in Snowflake", resName, obj.GetSpecName()))
		r.bestEffortPatchStatus(ctx, obj)

		return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
	}

	logger.Info("observe-only: resource exists, populating status", "resource", resName, "name", obj.GetSpecName())

	r.Adapter.ApplyObservation(obj, obs)
	conditions.SetReady(obj, fmt.Sprintf("%s is observable (observe-only — no mutations)", resName))
	conditions.SetSynced(obj, "Observe-only mode active — no CREATE/ALTER/DROP")
	obj.SetObservedGeneration(obj.GetGeneration())

	if err := r.patchStatus(ctx, obj); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: r.getRequeueInterval()}, nil
}

// patchStatus uses the resource version read by this reconciliation. A stale
// worker must never overwrite a later worker's binding or operation fence.
// Update a copy so the API response cannot undo in-memory adapter resolution.
func (r *GenericReconciler[T, S, D]) patchStatus(ctx context.Context, obj T) error {
	copy := obj.DeepCopyObject().(T)
	if err := r.Client.Status().Update(ctx, copy, client.FieldOwner(StatusFieldOwner)); err != nil {
		return fmt.Errorf("updating status: %w", err)
	}
	obj.SetResourceVersion(copy.GetResourceVersion())
	return nil
}

// patchMetadata persists labels and any late-initialized fields without
// losing resolved status. Conflicting user edits restart reconciliation.
func (r *GenericReconciler[T, S, D]) patchMetadata(ctx context.Context, obj, base T) error {
	copy := obj.DeepCopyObject().(T)
	if err := r.Client.Patch(ctx, copy, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("updating resource: %w", err)
	}
	obj.SetResourceVersion(copy.GetResourceVersion())
	obj.SetGeneration(copy.GetGeneration())
	return nil
}

// bestEffortPatchStatus patches status and logs a warning on failure.
// Used in error paths where the primary error must be returned.
func (r *GenericReconciler[T, S, D]) bestEffortPatchStatus(ctx context.Context, obj T) {
	if err := r.patchStatus(ctx, obj); err != nil {
		log.FromContext(ctx).Error(err, "best-effort status patch failed")
	}
}

// setLateInitializedAnnotation sets the late-initialized annotation on the
// object, replacing the former LateInitialized condition.
func setLateInitializedAnnotation[T ManagedResource](obj T) {
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = make(map[string]string)
	}

	ann[snowplanev1alpha1.AnnotationLateInitialized] = "true"
	obj.SetAnnotations(ann)
}

// executeSnowflakeOp runs an acknowledged write attempt once with metrics and
// standard error handling. On error it sets NotReady/NotSynced conditions,
// emits events, and attempts a best-effort status patch. The opName is used
// for metrics (e.g. "create", "alter"), and opVerb for human-readable event
// messages (e.g. "creating", "altering", "CREATE OR ALTER").
func (r *GenericReconciler[T, S, D]) executeSnowflakeOp(
	ctx context.Context,
	obj T,
	opName, opVerb string,
	opFn func() error,
) error {
	resName := r.Adapter.ResourceName()

	if b := obj.GetCommonStatus().Binding; b == nil || b.Phase != snowplanev1alpha1.BindingExecuting {
		return errors.New("missing write intent")
	}
	if err := metrics.ObserveSnowflakeOp(resName, opName, opFn); err != nil {
		err = r.publicFailure(err)
		// Record Snowflake error code for observability.
		if code, ok := snowflake.ExtractErrorCode(err); ok {
			provRef := obj.GetProviderRef()
			prov := provRef.Name
			if ns := provRef.Namespace; ns != "" {
				prov = ns + "/" + prov
			} else {
				prov = obj.GetNamespace() + "/" + prov
			}

			metrics.RecordSnowflakeErrorCode(prov, code)
		}

		if snowflake.IsTerminalError(err) {
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonTerminalError,
				fmt.Sprintf("Terminal error %s %s %q: %v", opVerb, resName, obj.GetSpecName(), err))
		} else {
			conditions.SetNotReady(obj, snowplanev1alpha1.ReasonReconcileError, err.Error())
			r.Recorder.Event(obj, corev1.EventTypeWarning, snowplanev1alpha1.ReasonReconcileError,
				fmt.Sprintf("Failed to %s %s %q: %v", opVerb, resName, obj.GetSpecName(), err))
		}

		// Use matching reason for Synced condition.
		if snowflake.IsTerminalError(err) {
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		} else {
			conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonReconcileError, err.Error())
		}

		r.bestEffortPatchStatus(ctx, obj)

		return err
	}

	return nil
}

// finalizeSpec computes the spec hash, stores it on the object, and updates the
// tracked-parameters list. On error it sets terminal conditions and attempts a
// best-effort status patch. This consolidates the repeated hash-computation +
// error-handling pattern used after every successful create/update/adopt.
func (r *GenericReconciler[T, S, D]) finalizeSpec(ctx context.Context, obj T) error {
	hash, err := obj.ComputeSpecHash()
	if err != nil {
		err = fmt.Errorf("computing spec hash: %w", err)
		conditions.SetNotReady(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		conditions.SetNotSynced(obj, snowplanev1alpha1.ReasonTerminalError, err.Error())
		r.bestEffortPatchStatus(ctx, obj)

		return err
	}

	obj.SetLastAppliedSpecHash(hash)
	obj.SetTrackedParametersList(r.Adapter.ComputeTrackedParameters(obj))
	obj.SetLastReconcileTime(&metav1.Time{Time: time.Now()})

	return nil
}

// checkLateInit performs optional late-initialization of spec fields from
// observed state. Only adapters implementing LateInitializer[T, D] are
// affected. The late-initialized annotation is set only when fields were
// actually modified.
func (r *GenericReconciler[T, S, D]) checkLateInit(obj T, obs *Observation[D], logger logr.Logger, resName string) {
	// A field comparison covers only user intent. Never turn observed defaults into desired values.
	if obj.GetCommonStatus().Comparison != nil {
		return
	}
	// The any() wrapper is required because Go generics do not allow direct
	// type assertion from one parameterised interface to another.
	if li, ok := any(r.Adapter).(LateInitializer[T, D]); ok {
		modified := li.LateInitialize(obj, obs)
		metrics.RecordLateInit(r.Adapter.ResourceName(), modified)

		if modified {
			setLateInitializedAnnotation(obj)
			logger.Info("late-initialized spec fields from observed state", resName, obj.GetSpecName())
		}
	}
}

// isCreateOrAlter returns true when CREATE OR ALTER should be used.
// Reads from spec.managementPolicies.createOrAlter (defaults to false).
func (r *GenericReconciler[T, S, D]) isCreateOrAlter(obj T) bool {
	return obj.GetManagementPolicies().IsCreateOrAlter()
}
