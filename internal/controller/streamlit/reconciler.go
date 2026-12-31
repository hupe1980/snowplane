// Package streamlit implements the reconciler for Streamlit resources.
package streamlit

import (
	"context"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	sigs "sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/drift"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/tracked"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

const (
	finalizerName = "snowplane.hupe1980.github.io/streamlit"
)

// SnowflakeClient is the Snowflake client interface used by this package.
type SnowflakeClient = clientfactory.SnowflakeClient

// Service defines operations the reconciler needs against Snowflake Streamlits.
type Service interface {
	Observe(ctx context.Context, name snowflake.SchemaObjectIdentifier) (*snowflake.StreamlitObservation, error)
	Create(ctx context.Context, opts snowflake.CreateStreamlitOptions) error
	Alter(ctx context.Context, opts snowflake.AlterStreamlitOptions) error
	Drop(ctx context.Context, name snowflake.SchemaObjectIdentifier) error
}

// ServiceFactory creates a Service from a Snowflake client.
type ServiceFactory func(ctx context.Context, sfClient SnowflakeClient, useRole string) (Service, func(context.Context), error)

// NewReconciler returns a new Streamlit reconciler backed by the generic framework.
func NewReconciler(c sigs.Client, factory *clientfactory.ClientFactory, recorder record.EventRecorder, rl *ratelimit.Limiter) *reconciler.GenericReconciler[*snowplanev1alpha1.Streamlit, Service, *snowflake.StreamlitObservation] {
	return NewReconcilerWithServiceFactory(c, factory, recorder, rl,
		reconciler.MakeServiceFactory(func(exec snowflake.SQLExecutor) Service {
			return snowflake.NewStreamlitClient(exec)
		}),
	)
}

// NewReconcilerWithServiceFactory is like NewReconciler but lets the caller
// supply a custom ServiceFactory for testing.
func NewReconcilerWithServiceFactory(
	c sigs.Client,
	factory *clientfactory.ClientFactory,
	recorder record.EventRecorder,
	rl *ratelimit.Limiter,
	sf ServiceFactory,
) *reconciler.GenericReconciler[*snowplanev1alpha1.Streamlit, Service, *snowflake.StreamlitObservation] {
	return reconciler.NewGenericReconciler(c, factory, recorder, rl, newAdapter(c, recorder, sf))
}

// newAdapter creates the BaseAdapter for Streamlit resources.
func newAdapter(c sigs.Client, recorder record.EventRecorder, sf ServiceFactory) *reconciler.BaseAdapter[*snowplanev1alpha1.Streamlit, Service, *snowflake.StreamlitObservation] {
	return &reconciler.BaseAdapter[*snowplanev1alpha1.Streamlit, Service, *snowflake.StreamlitObservation]{
		ResourceNameVal:  "streamlit",
		FinalizerNameVal: finalizerName,
		NewObjectFn:      func() *snowplanev1alpha1.Streamlit { return &snowplanev1alpha1.Streamlit{} },
		ServiceFactoryFn: sf,
		BuildIdentifierFn: func(obj *snowplanev1alpha1.Streamlit) (reconciler.Identifier, error) {
			dbName := snowflake.ParseDatabaseNameFromFQN(obj.Status.DatabaseName)
			schemaName := snowflake.ParseSchemaNameFromFQN(obj.Status.SchemaName)
			return snowflake.NewSchemaObjectIdentifier(dbName, schemaName, obj.Spec.Name), nil
		},
		ObserveFn: reconciler.MakeObserve(
			func(ctx context.Context, svc Service, id snowflake.SchemaObjectIdentifier) (*snowflake.StreamlitObservation, error) {
				return svc.Observe(ctx, id)
			},
			func(obs *snowflake.StreamlitObservation) bool { return obs.Exists },
		),
		CreateFn: reconciler.MakeCreate(func(ctx context.Context, svc Service, obj *snowplanev1alpha1.Streamlit, id snowflake.SchemaObjectIdentifier) error {
			opts := buildCreateOptions(obj, id)
			return svc.Create(ctx, opts)
		}),
		AlterFn: reconciler.MakeAlter(func(ctx context.Context, svc Service, opts *snowflake.AlterStreamlitOptions) error {
			return svc.Alter(ctx, *opts)
		}),
		DropFn: reconciler.MakeDrop(func(ctx context.Context, svc Service, id snowflake.SchemaObjectIdentifier) error {
			return svc.Drop(ctx, id)
		}),
		ValidateImmutableFn: validateImmutableFields,
		BuildAlterOptsFn: reconciler.MakeBuildAlterOpts(func(_ context.Context, obj *snowplanev1alpha1.Streamlit, id snowflake.SchemaObjectIdentifier, obs *reconciler.Observation[*snowflake.StreamlitObservation]) (reconciler.AlterOptions, error) {
			opts := buildAlterOptions(obj, id, obs.Detail)
			return &opts, nil
		}),
		ApplyObservationFn: func(obj *snowplanev1alpha1.Streamlit, obs *reconciler.Observation[*snowflake.StreamlitObservation]) {
			applyObservation(obj, obs.Detail)
		},
		DetectDriftFn: func(obj *snowplanev1alpha1.Streamlit, obs *reconciler.Observation[*snowflake.StreamlitObservation]) *drift.Result {
			return detectDrift(obj, obs.Detail)
		},
		PreReconcileFn: func(ctx context.Context, obj *snowplanev1alpha1.Streamlit) error {
			dbFQN, err := refresolver.PreReconcileDatabaseRef(ctx, c, recorder, obj,
				obj.Namespace, obj.Spec.DatabaseRef, obj.Spec.DatabaseName, obj.Status.DatabaseName)
			if err != nil {
				return err
			}

			obj.Status.DatabaseName = dbFQN

			schemaFQN, err := refresolver.PreReconcileSchemaRef(ctx, c, recorder, obj,
				obj.Namespace, obj.Spec.SchemaRef, obj.Spec.SchemaName, obj.Status.SchemaName)
			if err != nil {
				return err
			}

			obj.Status.SchemaName = schemaFQN

			warehouseName, err := refresolver.PreReconcileSourceRef(ctx, c, recorder, obj,
				obj.Namespace, obj.Spec.WarehouseRef, obj.Spec.WarehouseName, obj.Status.WarehouseName,
				"Warehouse",
				func() *snowplanev1alpha1.Warehouse { return &snowplanev1alpha1.Warehouse{} },
				snowplanev1alpha1.GroupVersion.WithKind("Warehouse"),
				func(w *snowplanev1alpha1.Warehouse) string { return w.Spec.Name },
			)
			if err != nil {
				return err
			}

			obj.Status.WarehouseName = warehouseName

			refresolver.SetAllReferencesResolvedCondition(obj,
				refresolver.RefDescriptor{KindLabel: "Database", Ref: obj.Spec.DatabaseRef, RawName: obj.Spec.DatabaseName},
				refresolver.RefDescriptor{KindLabel: "Schema", Ref: obj.Spec.SchemaRef, RawName: obj.Spec.SchemaName},
				refresolver.RefDescriptor{KindLabel: "Warehouse", Ref: obj.Spec.WarehouseRef, RawName: obj.Spec.WarehouseName},
			)

			return nil
		},
		SetupWatchesFn: refresolver.WatchScope(&snowplanev1alpha1.Streamlit{}, &snowplanev1alpha1.StreamlitList{},
			refresolver.On(&snowplanev1alpha1.Warehouse{}, ".spec.warehouseRef.name", func(o *snowplanev1alpha1.Streamlit) []string {
				return refresolver.ReferenceKeys(o.Namespace, o.Spec.WarehouseRef)
			}),
		),
	}
}

func validateImmutableFields(_ context.Context, obj *snowplanev1alpha1.Streamlit) error {
	if reconciler.ShouldSkipImmutableValidation(obj) {
		return nil
	}

	if obj.Status.ShowOutput != nil {
		if obj.Status.ShowOutput.Name != "" && obj.Spec.Name != obj.Status.ShowOutput.Name {
			return fmt.Errorf("spec.name is immutable after creation (current: %q, desired: %q)", obj.Status.ShowOutput.Name, obj.Spec.Name)
		}

		if obj.Status.ShowOutput.DatabaseName != "" && obj.Status.DatabaseName != "" {
			resolvedDB := snowflake.ParseDatabaseNameFromFQN(obj.Status.DatabaseName)
			if resolvedDB != obj.Status.ShowOutput.DatabaseName {
				return fmt.Errorf("spec.databaseRef is immutable after creation (current database: %q, resolved: %q)", obj.Status.ShowOutput.DatabaseName, resolvedDB)
			}
		}

		if obj.Status.ShowOutput.SchemaName != "" && obj.Status.SchemaName != "" {
			resolvedSchema := snowflake.ParseSchemaNameFromFQN(obj.Status.SchemaName)
			if resolvedSchema != obj.Status.ShowOutput.SchemaName {
				return fmt.Errorf("spec.schemaRef is immutable after creation (current schema: %q, resolved: %q)", obj.Status.ShowOutput.SchemaName, resolvedSchema)
			}
		}
	}

	return nil
}

func applyObservation(obj *snowplanev1alpha1.Streamlit, obs *snowflake.StreamlitObservation) {
	if obs.ShowOutput != nil {
		obj.Status.FullyQualifiedName = snowflake.NewSchemaObjectIdentifier(
			obs.ShowOutput.DatabaseName,
			obs.ShowOutput.SchemaName,
			obs.ShowOutput.Name,
		).FullyQualifiedName()
		obj.Status.DatabaseName = obs.ShowOutput.DatabaseName
		obj.Status.SchemaName = obs.ShowOutput.SchemaName

		obj.Status.ShowOutput = obs.ShowOutput
	}

	// Treat each observation independently. A failed DESCRIBE must not
	// carry a previous live marker or source revision into the new status.
	desc := obs.DescribeOutput
	if desc == nil {
		desc = &snowplanev1alpha1.StreamlitDescribeOutput{}
	}
	if desc.VersionState == "" {
		desc.VersionState = snowplanev1alpha1.StreamlitVersionUnknown
	}
	if desc.Runtime == "" {
		desc.Runtime = snowplanev1alpha1.StreamlitRuntimeUnknown
	}
	if desc.ExternalAccessState == "" {
		desc.ExternalAccessState = snowplanev1alpha1.StreamlitAccessUnknown
	}
	obj.Status.DescribeOutput = desc

	live := metav1.Condition{
		Type: "LiveVersion", Status: metav1.ConditionUnknown, Reason: "VersionUnknown",
		Message: "No confirmed live marker. Check DESCRIBE STREAMLIT and the current role",
	}
	switch {
	case desc.Runtime == snowplanev1alpha1.StreamlitRuntimeLegacyRoot:
		live.Reason = "LegacySource"
		live.Message = "Legacy ROOT_LOCATION apps do not report versioned delivery"
	case desc.VersionState == snowplanev1alpha1.StreamlitLivePresent:
		live.Status = metav1.ConditionTrue
		live.Reason = "LivePresent"
		live.Message = "Snowflake reports a live version. Its contents require independent verification"
	case desc.Runtime == snowplanev1alpha1.StreamlitRuntimeContainer:
		live.Reason = "ContainerRuntime"
		live.Message = "Container runtime delivery requires an independent deployment workflow"
	}
	conditions.Set(obj, live)
	conditions.Set(obj, metav1.Condition{
		Type: "ViewerReady", Status: metav1.ConditionUnknown, Reason: "ViewerUnverified",
		Message: "Verify access separately with a restricted viewer identity",
	})
}

func buildCreateOptions(obj *snowplanev1alpha1.Streamlit, id snowflake.SchemaObjectIdentifier) snowflake.CreateStreamlitOptions {
	opts := snowflake.CreateStreamlitOptions{
		Name:                       id,
		From:                       obj.Spec.From,
		MainFile:                   obj.Spec.MainFile,
		Comment:                    obj.Spec.Comment,
		Title:                      obj.Spec.Title,
		ExternalAccessIntegrations: obj.Spec.ExternalAccessIntegrations,
	}

	// Use resolved warehouse name from status.
	if obj.Status.WarehouseName != "" {
		opts.QueryWarehouse = &obj.Status.WarehouseName
	}

	return opts
}

func buildAlterOptions(obj *snowplanev1alpha1.Streamlit, id snowflake.SchemaObjectIdentifier, obs *snowflake.StreamlitObservation) snowflake.AlterStreamlitOptions {
	opts := snowflake.AlterStreamlitOptions{Name: id}
	opts.UnsetFields = streamlitResets(obj, obs)

	// Query warehouse — send if it differs.
	if obs.ShowOutput != nil && obj.Status.WarehouseName != "" &&
		obj.Status.WarehouseName != obs.ShowOutput.QueryWarehouse {
		wh := obj.Status.WarehouseName
		opts.QueryWarehouse = &wh
	}

	// Main file — use describe output for comparison.
	if obj.Spec.MainFile != nil && obs.DescribeOutput != nil && obs.DescribeOutput.MainFile != "" {
		if *obj.Spec.MainFile != obs.DescribeOutput.MainFile {
			opts.MainFile = obj.Spec.MainFile
		}
	}

	// Comment — set if changed.
	if obj.Spec.Comment != nil {
		if obs.ShowOutput == nil || *obj.Spec.Comment != obs.ShowOutput.Comment {
			opts.Comment = obj.Spec.Comment
		}
	}

	// Title — set if changed.
	if obj.Spec.Title != nil {
		if obs.ShowOutput == nil || *obj.Spec.Title != obs.ShowOutput.Title {
			opts.Title = obj.Spec.Title
		}
	}

	// Never infer a missing integration from an unavailable DESCRIBE.
	if len(obj.Spec.ExternalAccessIntegrations) > 0 && obs.DescribeOutput.AccessKnown() {
		want, have := integrationNames(obj, obs)
		if !slices.Equal(want, have) {
			opts.ExternalAccessIntegrations = &want
		}
	}

	return opts
}

// Integration identifiers are quoted. Preserve case while ignoring list order.
func integrationNames(obj *snowplanev1alpha1.Streamlit, obs *snowflake.StreamlitObservation) ([]string, []string) {
	want := slices.Clone(obj.Spec.ExternalAccessIntegrations)
	slices.Sort(want)
	return want, obs.DescribeOutput.ExternalAccessIntegrations
}

// Only reset properties that still differ. The same read verifies the
// result before the reconciler forgets which fields it used to manage.
func streamlitResets(obj *snowplanev1alpha1.Streamlit, obs *snowflake.StreamlitObservation) []string {
	fields := tracked.ComputeUnset(&obj.Spec, obj.Status.TrackedParameters)
	return slices.DeleteFunc(fields, func(field string) bool {
		switch field {
		case "COMMENT":
			return obs.ShowOutput != nil && obs.ShowOutput.Comment == ""
		case "TITLE":
			return obs.ShowOutput != nil && obs.ShowOutput.Title == ""
		case "EXTERNAL_ACCESS_INTEGRATIONS":
			return !obs.DescribeOutput.AccessKnown() || len(obs.DescribeOutput.ExternalAccessIntegrations) == 0
		}
		return false
	})
}

func detectDrift(obj *snowplanev1alpha1.Streamlit, obs *snowflake.StreamlitObservation) *drift.Result {
	d := drift.New()

	if obs.ShowOutput != nil {
		// Immutable fields.
		d.CompareStringValue("NAME", obj.Spec.Name, obs.ShowOutput.Name, true)
		d.CompareStringValue("DATABASE", snowflake.ParseDatabaseNameFromFQN(obj.Status.DatabaseName), obs.ShowOutput.DatabaseName, true)
		d.CompareStringValue("SCHEMA", snowflake.ParseSchemaNameFromFQN(obj.Status.SchemaName), obs.ShowOutput.SchemaName, true)

		// Mutable fields.
		if obj.Status.WarehouseName != "" {
			field := "QUERY_WAREHOUSE"
			if obj.Spec.WarehouseRef != nil {
				field = "QUERY_WAREHOUSE_REF"
			}
			d.CompareStringValue(field, obj.Status.WarehouseName, obs.ShowOutput.QueryWarehouse, false)
		}
		d.CompareString("COMMENT", obj.Spec.Comment, obs.ShowOutput.Comment, false)
		d.CompareString("TITLE", obj.Spec.Title, obs.ShowOutput.Title, false)

		for _, field := range streamlitResets(obj, obs) {
			d.CompareStringValue(field, "unset", "configured", false)
		}
		if obs.DescribeOutput != nil {
			if len(obj.Spec.ExternalAccessIntegrations) > 0 && obs.DescribeOutput.AccessKnown() {
				want, have := integrationNames(obj, obs)
				d.CompareStringValue("EXTERNAL_ACCESS_INTEGRATIONS", strings.Join(want, ", "), strings.Join(have, ", "), false)
			}
			d.CompareString("MAIN_FILE", obj.Spec.MainFile, obs.DescribeOutput.MainFile, false)
		}
	}

	return d.Result()
}
