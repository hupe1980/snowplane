// Package fieldexport implements the reconciler for FieldExport resources.
// Unlike other Snowplane controllers, FieldExport does not manage a Snowflake
// resource — it reads fields from managed resource statuses and writes them
// to ConfigMaps or Secrets.
package fieldexport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/metrics"
	"github.com/hupe1980/snowplane/internal/sharding"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
	"github.com/hupe1980/snowplane/internal/utils/finalizers"
)

const (
	controllerName  = "fieldexport"
	requeueInterval = 2 * time.Minute
	requeueFast     = 15 * time.Second
	finalizerName   = "snowplane.hupe1980.github.io/fieldexport"
)

// Reconciler reconciles FieldExport resources.
type Reconciler struct {
	client        client.Client
	cleanupReader client.Reader
	recorder      record.EventRecorder
}

// NewReconciler creates a new FieldExport reconciler.
func NewReconciler(c client.Client, recorder record.EventRecorder) *Reconciler {
	return &Reconciler{client: c, cleanupReader: c, recorder: recorder}
}

// Reconcile reads the source resource status, extracts the field at the
// specified path, and writes it to the target ConfigMap or Secret.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, retErr error) {
	logger := log.FromContext(ctx)
	start := time.Now()

	var fe snowplanev1alpha1.FieldExport
	if err := r.client.Get(ctx, req.NamespacedName, &fe); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	defer func() {
		metrics.ReconcileDuration.WithLabelValues(controllerName).Observe(time.Since(start).Seconds())

		reconcileResult := "success"
		if retErr != nil {
			reconcileResult = "error"
		}

		metrics.RecordReconcile(controllerName, reconcileResult)
	}()

	// Handle deletion — clean up exported key, then remove finalizer.
	if !fe.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, &fe)
	}

	// Ensure finalizer.
	if !finalizers.Has(&fe, finalizerName) {
		patchBase := fe.DeepCopy()
		finalizers.Add(&fe, finalizerName)

		if err := r.client.Patch(ctx, &fe, client.MergeFromWithOptions(patchBase, client.MergeFromWithOptimisticLock{})); err != nil {
			return ctrl.Result{}, err
		}

		// The primary watch resumes work once it sees this finalizer.
		return ctrl.Result{}, nil
	}

	// Sensitive field guard: reject sensitive-path → ConfigMap exports.
	// This check runs before general validation so it produces a specific,
	// actionable condition reason (SensitiveFieldGuard) rather than a generic
	// ValidationFailed. The guard also acts as defense-in-depth if CEL
	// admission is bypassed (e.g. --validate=false or direct API).
	if fe.Spec.To.Kind == snowplanev1alpha1.FieldExportTargetConfigMap &&
		snowplanev1alpha1.IsSensitiveStatusPath(fe.Spec.From.Resource.Kind, fe.Spec.From.Path) {
		msg := fmt.Sprintf("path %q is sensitive for kind %q and must not be exported to a ConfigMap; use a Secret target",
			fe.Spec.From.Path, fe.Spec.From.Resource.Kind)
		conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonSensitiveFieldGuard, msg)
		conditions.SetNotSynced(&fe, snowplanev1alpha1.ReasonSensitiveFieldGuard, msg)
		r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonSensitiveFieldGuard, msg)
		r.bestEffortPatchStatus(ctx, &fe)

		return ctrl.Result{}, nil // Terminal — do not requeue.
	}

	// Defense-in-depth: validate spec beyond what CEL rules enforce.
	if err := fe.Spec.Validate(); err != nil {
		msg := fmt.Sprintf("validation failed: %v", err)
		conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonValidationFailed, msg)
		conditions.SetNotSynced(&fe, snowplanev1alpha1.ReasonValidationFailed, msg)
		r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonValidationFailed, msg)
		r.bestEffortPatchStatus(ctx, &fe)

		return ctrl.Result{}, nil // Terminal — do not requeue.
	}

	// Step 1: Resolve source resource (same namespace as FieldExport).
	source, err := r.fetchSourceResource(ctx, fe.Spec.From.Resource.Kind, fe.Spec.From.Resource.Name, fe.Namespace)
	if err != nil {
		if apierrors.IsNotFound(err) {
			msg := fmt.Sprintf("source resource %s/%s not found", fe.Spec.From.Resource.Kind, fe.Spec.From.Resource.Name)
			conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonDependencyNotReady, msg)
			r.bestEffortPatchStatus(ctx, &fe)
			r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonDependencyNotReady, msg)

			return ctrl.Result{RequeueAfter: requeueFast}, nil
		}

		return ctrl.Result{}, fmt.Errorf("fetching source resource: %w", err)
	}

	// Step 2: Check source is Ready.
	if !isSourceReady(source) {
		msg := fmt.Sprintf("source %s/%s is not Ready", fe.Spec.From.Resource.Kind, fe.Spec.From.Resource.Name)
		conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonDependencyNotReady, msg)
		r.bestEffortPatchStatus(ctx, &fe)
		r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonDependencyNotReady, msg)

		return ctrl.Result{RequeueAfter: requeueFast}, nil
	}

	// Step 3: Extract value at path.
	value, found, err := ExtractFieldValue(source.Object, fe.Spec.From.Path)
	if err != nil {
		conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonTerminalError,
			fmt.Sprintf("invalid path expression %q: %v", fe.Spec.From.Path, err))
		r.bestEffortPatchStatus(ctx, &fe)
		r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonTerminalError,
			fmt.Sprintf("path %q evaluation error: %v", fe.Spec.From.Path, err))

		return ctrl.Result{}, nil // Terminal — don't requeue.
	}

	if !found {
		msg := fmt.Sprintf("path %q not found in resource %s/%s", fe.Spec.From.Path, fe.Spec.From.Resource.Kind, fe.Spec.From.Resource.Name)
		conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonTerminalError, msg)
		r.bestEffortPatchStatus(ctx, &fe)
		r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonTerminalError, msg)

		return ctrl.Result{}, nil // Terminal — don't requeue.
	}

	valueStr := formatValue(value)

	// Step 4: Write to target (same namespace as FieldExport).
	if err := r.syncTarget(ctx, &fe, &valueStr); err != nil {
		conditions.SetNotReady(&fe, snowplanev1alpha1.ReasonReconcileError,
			fmt.Sprintf("writing to %s/%s failed, check target ownership and permissions", fe.Spec.To.Kind, fe.Spec.To.Name))
		r.bestEffortPatchStatus(ctx, &fe)
		r.recorder.Event(&fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonReconcileError,
			fmt.Sprintf("failed to write to %s/%s, check target ownership and permissions", fe.Spec.To.Kind, fe.Spec.To.Name))

		return ctrl.Result{}, err
	}

	// Step 5: Update status only if the exported value or conditions changed.
	previousStatus := fe.Status.DeepCopy()
	// Even a fingerprint can identify a low-entropy Secret value. For
	// Secrets report readiness without disclosing value changes.
	newHash := ""
	if fe.Spec.To.Kind == snowplanev1alpha1.FieldExportTargetConfigMap {
		hash := sha256.Sum256([]byte(valueStr))
		newHash = hex.EncodeToString(hash[:])
	}

	if !conditions.IsTrue(&fe, snowplanev1alpha1.TypeReady) || fe.Status.LastExportedValueHash != newHash {
		r.recorder.Event(&fe, corev1.EventTypeNormal, snowplanev1alpha1.ReasonReconcileSuccess,
			fmt.Sprintf("exported %s/%s path=%q to %s/%s key=%q",
				fe.Spec.From.Resource.Kind, fe.Spec.From.Resource.Name,
				fe.Spec.From.Path, fe.Spec.To.Kind, fe.Spec.To.Name, fe.Spec.To.Key))
	}

	fe.Status.LastExportedValueHash = newHash
	conditions.SetReady(&fe, fmt.Sprintf("exported to %s/%s key=%q", fe.Spec.To.Kind, fe.Spec.To.Name, fe.Spec.To.Key))
	conditions.SetSynced(&fe, "Export completed successfully")

	if !reflect.DeepEqual(*previousStatus, fe.Status) {
		if err := r.patchStatus(ctx, &fe); err != nil {
			return ctrl.Result{}, err
		}
	}

	logger.V(1).Info("field exported successfully",
		"source", fmt.Sprintf("%s/%s", fe.Spec.From.Resource.Kind, fe.Spec.From.Resource.Name),
		"path", fe.Spec.From.Path,
		"target", fmt.Sprintf("%s/%s.%s", fe.Spec.To.Kind, fe.Spec.To.Name, fe.Spec.To.Key))

	return ctrl.Result{RequeueAfter: requeueInterval}, nil
}

// reconcileDelete cleans up the exported key from the target ConfigMap/Secret
// and removes the finalizer.
func (r *Reconciler) reconcileDelete(ctx context.Context, fe *snowplanev1alpha1.FieldExport) (ctrl.Result, error) {
	if finalizers.Has(fe, finalizerName) {
		if !snowplanev1alpha1.IsAbandonOnDelete(fe.Annotations) {
			if err := r.syncTarget(ctx, fe, nil); err != nil {
				msg := fmt.Sprintf("cannot clean up %s/%s key %q, retrying", fe.Spec.To.Kind, fe.Spec.To.Name, fe.Spec.To.Key)
				conditions.SetNotSynced(fe, snowplanev1alpha1.ReasonReconcileError, msg)
				r.bestEffortPatchStatus(ctx, fe)
				r.recorder.Event(fe, corev1.EventTypeWarning, snowplanev1alpha1.ReasonReconcileError, msg)
				return ctrl.Result{}, err
			}
		}

		patchBase := fe.DeepCopy()
		finalizers.Remove(fe, finalizerName)

		if err := r.client.Patch(ctx, fe, client.MergeFromWithOptions(patchBase, client.MergeFromWithOptimisticLock{})); err != nil {
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, nil
}

// SetupWithManager registers the FieldExport controller with the manager.
// DesiredStateChanged prevents status-only updates from triggering
// reconciliation, avoiding self-triggering loops when patchStatus updates
// .status.lastExportedValueHash. It also triggers on Snowplane annotation
// changes (e.g., abandon-on-delete) without waiting for periodic resync.
//
// Source resource watches: when a source Snowplane managed resource
// transitions to Ready or its status changes, FieldExports referencing it
// are immediately re-reconciled instead of waiting up to 2 minutes.
//
// Target watches: when a target ConfigMap/Secret managed by
// snowplane-fieldexport is deleted or modified, FieldExports targeting it
// are immediately re-reconciled to restore the exported value.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager, maxConcurrent int, shardPredicate predicate.Predicate, watchSecrets bool) error {
	ctx := context.Background()
	r.cleanupReader = mgr.GetAPIReader()

	// Index FieldExports by source resource for efficient lookup on source changes.
	if err := mgr.GetFieldIndexer().IndexField(ctx, &snowplanev1alpha1.FieldExport{},
		indexSourceRef, extractSourceRef,
	); err != nil {
		return fmt.Errorf("creating index %s: %w", indexSourceRef, err)
	}

	// Index FieldExports by target for efficient lookup on target changes.
	if err := mgr.GetFieldIndexer().IndexField(ctx, &snowplanev1alpha1.FieldExport{},
		indexTargetRef, extractTargetRef,
	); err != nil {
		return fmt.Errorf("creating index %s: %w", indexTargetRef, err)
	}

	bldr := ctrl.NewControllerManagedBy(mgr).
		For(&snowplanev1alpha1.FieldExport{},
			builder.WithPredicates(sharding.Primary(reconciler.DesiredStateChanged(finalizerName), shardPredicate))).
		// Watch target ConfigMaps managed by snowplane-fieldexport.
		Watches(&corev1.ConfigMap{},
			refresolver.EnqueueByKey(r.mapTargetToFieldExports),
			builder.WithPredicates(managedByFieldExportPredicate())).
		Named("fieldexport").
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrent})

	if watchSecrets {
		bldr.Watches(&corev1.Secret{},
			refresolver.EnqueueByKey(r.mapTargetToFieldExports),
			builder.WithPredicates(managedByFieldExportPredicate()))
	}

	// Watch all Snowplane managed resource types as potential sources.
	// Status changes (e.g. Ready condition, showOutput) trigger re-reconciliation
	// of FieldExports that reference the changed resource, reducing propagation
	// latency from 2 minutes to near-instant.
	for _, src := range sourceResourceTypes() {
		bldr.Watches(src,
			refresolver.EnqueueByKey(r.mapSourceToFieldExports))
	}

	return bldr.Complete(sharding.ForRequests(shardPredicate, r))
}

// fetchSourceResource loads the source Snowplane managed resource as unstructured.
func (r *Reconciler) fetchSourceResource(ctx context.Context, kind, name, namespace string) (*unstructured.Unstructured, error) {
	gvk := schema.GroupVersionKind{
		Group:   snowplanev1alpha1.GroupVersion.Group,
		Version: snowplanev1alpha1.GroupVersion.Version,
		Kind:    kind,
	}

	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)

	if err := r.client.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, u); err != nil {
		return nil, err
	}

	return u, nil
}

// isSourceReady only exports current status from live source resources.
func isSourceReady(u *unstructured.Unstructured) bool {
	if !u.GetDeletionTimestamp().IsZero() {
		return false
	}
	conditionsRaw, found, err := unstructured.NestedSlice(u.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}

	for _, c := range conditionsRaw {
		cond, ok := c.(map[string]interface{})
		if !ok {
			continue
		}

		if condType, _ := cond["type"].(string); condType == "Ready" {
			status, _ := cond["status"].(string)
			observed, _ := cond["observedGeneration"].(int64)
			return status == string(metav1.ConditionTrue) && observed == u.GetGeneration()
		}
	}

	return false
}

// ExtractFieldValue extracts a value from the unstructured object using a
// dot-notation path. The path starts with a dot, e.g. ".status.showOutput.name".
//
// Supported path syntax: dot-separated field names (e.g. ".status.showOutput.name").
// Array indexing (e.g. ".status.conditions[0].message") is not supported;
// use direct field names for scalar values in status.
func ExtractFieldValue(obj map[string]interface{}, path string) (interface{}, bool, error) {
	// Normalize: strip leading dot, split on dots.
	p := strings.TrimPrefix(path, ".")
	if p == "" {
		return nil, false, fmt.Errorf("empty path")
	}

	// Defense-in-depth: reject paths that don't start with "status."
	// CRD validation enforces this, but if bypassed (e.g. --validate=false),
	// this prevents reading arbitrary fields like .metadata.annotations.
	if !strings.HasPrefix(p, "status.") || strings.HasSuffix(p, ".") || strings.Contains(p, "..") {
		return nil, false, fmt.Errorf("expected a dot-separated field below .status")
	}

	val, found, err := unstructured.NestedFieldNoCopy(obj, strings.Split(p, ".")...)
	if err != nil {
		// NestedFieldNoCopy includes the encountered value in its error.
		// Conditions and events must never contain exported values.
		return nil, false, fmt.Errorf("path traverses a non-object field")
	}

	return val, found, nil
}

// formatValue converts the extracted value to a string representation suitable
// for storing in ConfigMaps/Secrets. Primitive types use simple formatting;
// complex types (maps, slices) are JSON-encoded for fidelity.
func formatValue(v interface{}) string {
	if v == nil {
		return ""
	}

	switch v.(type) {
	case map[string]interface{}, []interface{}:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}

		return string(b)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// patchStatus uses Server-Side Apply (SSA) to update the status subresource.
// SSA eliminates the need for ResourceVersion-based conflict detection —
// the server resolves ownership via managedFields instead.
func (r *Reconciler) patchStatus(ctx context.Context, fe *snowplanev1alpha1.FieldExport) error {
	// SSA requires TypeMeta in the patch payload.
	fe.SetGroupVersionKind(snowplanev1alpha1.GroupVersion.WithKind("FieldExport"))

	// SSA patch objects must not contain managedFields.
	fe.SetManagedFields(nil)

	return r.client.SubResource("status").Patch(ctx, fe, client.Apply, //nolint:staticcheck // client.Apply removal requires generated ApplyConfiguration types
		client.FieldOwner(reconciler.StatusFieldOwner),
		client.ForceOwnership,
	)
}

// bestEffortPatchStatus patches status and logs any error without
// propagating it. Used when the primary reconcile result (requeue timing
// or a different error) must not be defeated by a status-patch failure.
func (r *Reconciler) bestEffortPatchStatus(ctx context.Context, fe *snowplanev1alpha1.FieldExport) {
	if err := r.patchStatus(ctx, fe); err != nil {
		log.FromContext(ctx).Error(err, "best-effort status patch failed",
			"fieldExport", fe.Name, "namespace", fe.Namespace)
	}
}

// ---------------------------------------------------------------------------
// Watch infrastructure
// ---------------------------------------------------------------------------

// Field index keys for FieldExport cross-resource watches.
const (
	// indexSourceRef indexes FieldExports by source resource "Kind/Name".
	indexSourceRef = ".spec.from.resource.ref"

	// indexTargetRef indexes FieldExports by target "Kind/Name".
	indexTargetRef = ".spec.to.ref"

	// managedByLabel is the label applied to ConfigMaps/Secrets created by
	// the FieldExport controller.
	managedByLabel = "app.kubernetes.io/managed-by"

	// managedByValue is the value of the managed-by label.
	managedByValue = "snowplane-fieldexport"
)

// extractSourceRef returns the composite index key "Kind/Name" for a FieldExport's
// source resource.
func extractSourceRef(obj client.Object) []string {
	fe, ok := obj.(*snowplanev1alpha1.FieldExport)
	if !ok {
		return nil
	}

	return []string{fe.Spec.From.Resource.Kind + "/" + fe.Spec.From.Resource.Name}
}

// extractTargetRef returns the composite index key "Kind/Name" for a FieldExport's
// target resource.
func extractTargetRef(obj client.Object) []string {
	fe, ok := obj.(*snowplanev1alpha1.FieldExport)
	if !ok {
		return nil
	}

	return []string{string(fe.Spec.To.Kind) + "/" + fe.Spec.To.Name}
}

// sourceResourceTypes returns all typed Snowplane managed resource objects
// that FieldExport can reference as sources. This list MUST match
// ValidFieldExportSourceKinds in api/v1alpha1/validation.go — the
// TestSourceResourceTypes_MatchesValidKinds test enforces this.
func sourceResourceTypes() []client.Object {
	return []client.Object{
		&snowplanev1alpha1.Alert{},
		&snowplanev1alpha1.Database{},
		&snowplanev1alpha1.Schema{},
		&snowplanev1alpha1.Warehouse{},
		&snowplanev1alpha1.AccountRole{},
		&snowplanev1alpha1.DatabaseRole{},
		&snowplanev1alpha1.User{},
		&snowplanev1alpha1.GrantPrivilegesToAccountRole{},
		&snowplanev1alpha1.GrantPrivilegesToDatabaseRole{},
		&snowplanev1alpha1.GrantPrivilegesToShare{},
		&snowplanev1alpha1.AccountRoleAssignment{},
		&snowplanev1alpha1.DatabaseRoleAssignment{},
		&snowplanev1alpha1.GrantOwnership{},
		&snowplanev1alpha1.Table{},
		&snowplanev1alpha1.View{},
		&snowplanev1alpha1.ExternalStage{},
		&snowplanev1alpha1.InternalStage{},
		&snowplanev1alpha1.Task{},
		&snowplanev1alpha1.StreamOnTable{},
		&snowplanev1alpha1.StreamOnView{},
		&snowplanev1alpha1.StreamOnExternalTable{},
		&snowplanev1alpha1.StreamOnDirectoryTable{},
		&snowplanev1alpha1.StreamOnDynamicTable{},
		&snowplanev1alpha1.DynamicTable{},
		&snowplanev1alpha1.Tag{},
		&snowplanev1alpha1.NetworkPolicy{},
		&snowplanev1alpha1.NetworkRule{},
		&snowplanev1alpha1.ResourceMonitor{},
		&snowplanev1alpha1.MaskingPolicy{},
		&snowplanev1alpha1.RowAccessPolicy{},
		&snowplanev1alpha1.PasswordPolicy{},
		&snowplanev1alpha1.AuthenticationPolicy{},
		&snowplanev1alpha1.FileFormat{},
		&snowplanev1alpha1.Pipe{},
		&snowplanev1alpha1.StorageIntegrationAWS{},
		&snowplanev1alpha1.StorageIntegrationGCS{},
		&snowplanev1alpha1.StorageIntegrationAzure{},
		&snowplanev1alpha1.ExternalVolume{},
		&snowplanev1alpha1.CortexSearchService{},
		&snowplanev1alpha1.SAML2Integration{},
		&snowplanev1alpha1.ExternalOAuthIntegration{},
		&snowplanev1alpha1.SCIMIntegration{},
		&snowplanev1alpha1.APIIntegration{},
		&snowplanev1alpha1.SecondaryDatabase{},
		&snowplanev1alpha1.SharedDatabase{},
		&snowplanev1alpha1.FailoverGroup{},
		&snowplanev1alpha1.EmailNotificationIntegration{},
		&snowplanev1alpha1.QueueNotificationIntegration{},
		&snowplanev1alpha1.WebhookNotificationIntegration{},
		&snowplanev1alpha1.TagAssociation{},
		&snowplanev1alpha1.NetworkPolicyAttachment{},
		&snowplanev1alpha1.PasswordPolicyAttachment{},
		&snowplanev1alpha1.MaskingPolicyApplication{},
		&snowplanev1alpha1.TableConstraint{},
		&snowplanev1alpha1.Sequence{},
		&snowplanev1alpha1.ExternalTable{},
		&snowplanev1alpha1.MaterializedView{},
		&snowplanev1alpha1.ProcedureSQL{},
		&snowplanev1alpha1.ProcedureJavascript{},
		&snowplanev1alpha1.ProcedurePython{},
		&snowplanev1alpha1.ProcedureJava{},
		&snowplanev1alpha1.ProcedureScala{},
		&snowplanev1alpha1.FunctionSQL{},
		&snowplanev1alpha1.FunctionJavascript{},
		&snowplanev1alpha1.FunctionPython{},
		&snowplanev1alpha1.FunctionJava{},
		&snowplanev1alpha1.FunctionScala{},
		&snowplanev1alpha1.SecretWithClientCredentials{},
		&snowplanev1alpha1.SecretWithAuthorizationCodeGrant{},
		&snowplanev1alpha1.SecretWithBasicAuthentication{},
		&snowplanev1alpha1.SecretWithGenericString{},
		&snowplanev1alpha1.APIAuthenticationIntegrationWithClientCredentials{},
		&snowplanev1alpha1.APIAuthenticationIntegrationWithAuthorizationCodeGrant{},
		&snowplanev1alpha1.APIAuthenticationIntegrationWithJWTBearer{},
		&snowplanev1alpha1.SQLStatement{},
		&snowplanev1alpha1.ComputePool{},
		&snowplanev1alpha1.ExternalFunction{},
		&snowplanev1alpha1.ImageRepository{},
		&snowplanev1alpha1.Service{},
		&snowplanev1alpha1.Share{},
		&snowplanev1alpha1.GitRepository{},
		&snowplanev1alpha1.DBTProject{},
		&snowplanev1alpha1.Streamlit{},
		&snowplanev1alpha1.OAuthIntegrationForCustomClients{},
		&snowplanev1alpha1.OAuthIntegrationForPartnerApplications{},
		&snowplanev1alpha1.PrimaryConnection{},
		&snowplanev1alpha1.SecondaryConnection{},
	}
}

// mapSourceToFieldExports maps a changed Snowplane managed resource to all
// FieldExports that reference it. This enables near-instant propagation of
// source status changes (e.g. becoming Ready) to FieldExports.
func (r *Reconciler) mapSourceToFieldExports(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.mapFieldExports(ctx, obj, indexSourceRef)
}

// mapTargetToFieldExports restores exports when their target changes.
func (r *Reconciler) mapTargetToFieldExports(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.mapFieldExports(ctx, obj, indexTargetRef)
}

func (r *Reconciler) mapFieldExports(ctx context.Context, obj client.Object, index string) []reconcile.Request {
	kind := obj.GetObjectKind().GroupVersionKind().Kind
	if kind == "" {
		gvks, _, err := r.client.Scheme().ObjectKinds(obj)
		if err != nil || len(gvks) == 0 {
			log.FromContext(ctx).Error(err, "resolving FieldExport watch kind", "object", client.ObjectKeyFromObject(obj))
			return nil
		}
		kind = gvks[0].Kind
	}

	var exports snowplanev1alpha1.FieldExportList
	if err := r.client.List(ctx, &exports,
		client.InNamespace(obj.GetNamespace()),
		client.MatchingFields{index: kind + "/" + obj.GetName()},
	); err != nil {
		log.FromContext(ctx).Error(err, "listing FieldExports", "index", index, "object", client.ObjectKeyFromObject(obj))
		return nil
	}

	requests := make([]reconcile.Request, 0, len(exports.Items))
	for i := range exports.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&exports.Items[i])})
	}
	return requests
}

// managedByFieldExportPredicate returns a predicate that only accepts
// ConfigMaps/Secrets with the managed-by label set to "snowplane-fieldexport".
// This drastically reduces watch noise from unrelated ConfigMaps/Secrets.
func managedByFieldExportPredicate() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		labels := obj.GetLabels()
		return labels != nil && labels[managedByLabel] == managedByValue
	})
}
