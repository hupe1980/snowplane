package reconciler

import (
	"context"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/drift"
	"github.com/hupe1980/snowplane/internal/tracked"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// Compare the exact read already made by the adapter. Missing parameter
// rows cannot establish equality, even if the corresponding Go value is zero.
func (r *GenericReconciler[T, S, D]) compare(obj T, obs *Observation[D]) *api.Comparison {
	status := obj.GetCommonStatus()
	status.Comparison = nil
	if obs == nil || !obs.Exists {
		return nil
	}
	var missing []string
	need := func(field string, unknown bool) {
		if unknown {
			missing = append(missing, field)
		}
	}
	switch o := any(obs.Detail).(type) {
	case *sf.DatabaseObservation:
		db, ok := any(obj).(*api.Database)
		if !ok {
			return nil
		}
		if o == nil || o.ShowOutput == nil {
			return incomplete(status, obj.GetGeneration())
		}
		s := &db.Spec
		missing = tracked.ComputeUnset(s, db.Status.TrackedParameters)
		p := o.Parameters
		need("DATA_RETENTION_TIME_IN_DAYS", s.DataRetentionTimeInDays != nil && (p == nil || p.DataRetentionTimeInDays == nil))
		need("MAX_DATA_EXTENSION_TIME_IN_DAYS", s.MaxDataExtensionTimeInDays != nil && (p == nil || p.MaxDataExtensionTimeInDays == nil))
		need("REPLACE_INVALID_CHARACTERS", s.ReplaceInvalidCharacters != nil && (p == nil || p.ReplaceInvalidCharacters == nil))
		need("DEFAULT_DDL_COLLATION", s.DefaultDDLCollation != nil && (p == nil || p.DefaultDDLCollation == ""))
		need("CATALOG", s.Catalog != nil && (p == nil || p.Catalog == ""))
		need("EXTERNAL_VOLUME", s.ExternalVolume != nil && (p == nil || p.ExternalVolume == ""))
		need("STORAGE_SERIALIZATION_POLICY", s.StorageSerializationPolicy != nil && (p == nil || p.StorageSerializationPolicy == ""))
		need("LOG_LEVEL", s.LogLevel != nil && (p == nil || p.LogLevel == ""))
		need("METRIC_LEVEL", s.MetricLevel != nil && (p == nil || p.MetricLevel == ""))
		need("TRACE_LEVEL", s.TraceLevel != nil && (p == nil || p.TraceLevel == ""))
	case *sf.SchemaObservation:
		schema, ok := any(obj).(*api.Schema)
		if !ok {
			return nil
		}
		if o == nil || o.ShowOutput == nil {
			return incomplete(status, obj.GetGeneration())
		}
		s := &schema.Spec
		missing = tracked.ComputeUnset(s, schema.Status.TrackedParameters)
		p := o.Parameters
		need("DATA_RETENTION_TIME_IN_DAYS", s.DataRetentionTimeInDays != nil && (p == nil || p.DataRetentionTimeInDays == nil))
		need("MAX_DATA_EXTENSION_TIME_IN_DAYS", s.MaxDataExtensionTimeInDays != nil && (p == nil || p.MaxDataExtensionTimeInDays == nil))
		need("REPLACE_INVALID_CHARACTERS", s.ReplaceInvalidCharacters != nil && (p == nil || p.ReplaceInvalidCharacters == nil))
		need("DEFAULT_DDL_COLLATION", s.DefaultDDLCollation != nil && (p == nil || p.DefaultDDLCollation == ""))
		need("STORAGE_SERIALIZATION_POLICY", s.StorageSerializationPolicy != nil && (p == nil || p.StorageSerializationPolicy == ""))
		need("LOG_LEVEL", s.LogLevel != nil && (p == nil || p.LogLevel == ""))
		need("METRIC_LEVEL", s.MetricLevel != nil && (p == nil || p.MetricLevel == ""))
		need("TRACE_LEVEL", s.TraceLevel != nil && (p == nil || p.TraceLevel == ""))
	case *sf.StreamlitObservation:
		app, ok := any(obj).(*api.Streamlit)
		if !ok {
			return nil
		}
		if o == nil || o.ShowOutput == nil {
			return incomplete(status, obj.GetGeneration())
		}
		desc := o.DescribeOutput
		need("MAIN_FILE", app.Spec.MainFile != nil && (desc == nil || desc.MainFile == ""))
		networkManaged := len(app.Spec.ExternalAccessIntegrations) > 0 || slices.Contains(app.Status.TrackedParameters, "EXTERNAL_ACCESS_INTEGRATIONS")
		need("EXTERNAL_ACCESS_INTEGRATIONS", networkManaged && !desc.AccessKnown())
		if len(missing) > 0 {
			// A pending managed change returns before the normal status refresh.
			// Replace old access and live evidence with this observation.
			r.Adapter.ApplyObservation(obj, obs)
		}
	case *sf.WarehouseObservation:
		wh, ok := any(obj).(*api.Warehouse)
		if !ok {
			return nil
		}
		if o == nil || o.ShowOutput == nil {
			return incomplete(status, obj.GetGeneration())
		}
		s := &wh.Spec
		missing = tracked.ComputeUnset(s, wh.Status.TrackedParameters)
		p := o.Parameters
		need("WAREHOUSE_SIZE", s.WarehouseSize != nil && o.ShowOutput.Size == "")
		need("WAREHOUSE_TYPE", s.WarehouseType != nil && o.ShowOutput.Type == "")
		need("SCALING_POLICY", s.ScalingPolicy != nil && o.ShowOutput.ScalingPolicy == "")
		need("MIN_CLUSTER_COUNT", s.MinClusterCount != nil && o.ShowOutput.MinClusterCount == 0)
		need("MAX_CLUSTER_COUNT", s.MaxClusterCount != nil && o.ShowOutput.MaxClusterCount == 0)
		need("GENERATION", s.Generation != nil)
		need("RESOURCE_CONSTRAINT", s.ResourceConstraint != nil)
		need("MAX_CONCURRENCY_LEVEL", s.MaxConcurrencyLevel != nil && (p == nil || p.MaxConcurrencyLevel == nil))
		need("QUERY_ACCELERATION_MAX_SCALE_FACTOR", s.QueryAccelerationMaxScaleFactor != nil && (p == nil || p.QueryAccelerationMaxScaleFactor == nil))
		need("ENABLE_QUERY_ACCELERATION", s.EnableQueryAcceleration != nil && (p == nil || p.EnableQueryAcceleration == nil))
		need("STATEMENT_TIMEOUT_IN_SECONDS", s.StatementTimeoutInSeconds != nil && (p == nil || p.StatementTimeoutInSeconds == nil))
		need("STATEMENT_QUEUED_TIMEOUT_IN_SECONDS", s.StatementQueuedTimeoutInSeconds != nil && (p == nil || p.StatementQueuedTimeoutInSeconds == nil))
	default:
		return nil
	}
	status.Comparison = drift.Project(obj.GetGeneration(), r.Adapter.DetectDrift(obj, obs), missing)
	return status.Comparison
}

func incomplete(status *api.CommonStatus, generation int64) *api.Comparison {
	status.Comparison = drift.Project(generation, nil, nil)
	return status.Comparison
}

func (r *GenericReconciler[T, S, D]) waiting(ctx context.Context, obj T) (ctrl.Result, error) {
	b := obj.GetCommonStatus().Binding
	if b != nil && (b.Phase == api.BindingVerifying || b.Phase == api.BindingCreated) {
		b.VerificationReads++
		if b.VerificationReads >= 5 || b.PendingSince == nil || time.Since(b.PendingSince.Time) > 5*time.Minute {
			return r.hold(ctx, obj)
		}
	}
	const msg = "Waiting for conclusive field observations. Check status.comparison, privileges and previously managed fields"
	conditions.SetNotReady(obj, api.ReasonVerificationPending, msg)
	conditions.SetNotSynced(obj, api.ReasonVerificationPending, msg)
	return ctrl.Result{RequeueAfter: 15 * time.Second}, r.patchStatus(ctx, obj)
}

func (r *GenericReconciler[T, S, D]) markWrite(ctx context.Context, obj T, phase api.BindingPhase) error {
	b := obj.GetCommonStatus().Binding
	b.Phase = phase
	b.AttemptGeneration = obj.GetGeneration()
	b.VerificationReads = 0
	now := metav1.Now()
	b.PendingSince = &now
	message := "Awaiting verified update"
	if phase == api.BindingReverting {
		message = "Awaiting acknowledgement of remote cleanup"
	}
	conditions.SetNotReady(obj, api.ReasonVerificationPending, message)
	conditions.SetNotSynced(obj, api.ReasonVerificationPending, message)
	return r.patchStatus(ctx, obj)
}

// Keep provider text out of comparisons, public diagnostics and queue errors.
// Preserve the cause for typed errors and classification.
type comparisonFailure struct{ cause error }

func (comparisonFailure) Error() string {
	return "Snowflake operation failed. Check the provider role, connection and restricted query history"
}
func (e comparisonFailure) Unwrap() error { return e.cause }
func (r *GenericReconciler[T, S, D]) publicFailure(err error) error {
	var detail D
	switch any(detail).(type) {
	case *sf.DatabaseObservation, *sf.SchemaObservation, *sf.WarehouseObservation, *sf.StreamlitObservation:
		return comparisonFailure{err}
	}
	return err
}
