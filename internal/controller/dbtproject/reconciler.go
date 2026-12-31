// Package dbtproject inspects existing Snowflake dbt deployments.
package dbtproject

import (
	"context"
	"errors"
	"net/url"

	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/drift"
	"github.com/hupe1980/snowplane/internal/ratelimit"
)

type readerService interface {
	Observe(context.Context, snowflake.SchemaObjectIdentifier, snowflake.DBTProjectExpectation) (*snowflake.DBTProjectObservation, error)
}

type projectID struct {
	snowflake.SchemaObjectIdentifier
	namespace  string
	provider   api.ProviderReference
	repository api.ObjectReference
	expected   snowflake.DBTProjectExpectation
}

var errReadOnly = errors.New("DBTProject supports observation only")

// NewReconciler constructs an inspection-only controller with no deployment service.
func NewReconciler(c client.Client, factory *clientfactory.ClientFactory, recorder record.EventRecorder, rl *ratelimit.Limiter) *reconciler.GenericReconciler[*api.DBTProject, readerService, *snowflake.DBTProjectObservation] {
	return reconciler.NewGenericReconciler(c, factory, recorder, rl, newAdapter(c, recorder))
}

func identifier(obj *api.DBTProject) snowflake.SchemaObjectIdentifier {
	return snowflake.NewSchemaObjectIdentifier(snowflake.ParseDatabaseNameFromFQN(obj.Status.DatabaseName), snowflake.ParseSchemaNameFromFQN(obj.Status.SchemaName), obj.Spec.Name)
}

// Match the object observed by the GitRepository controller. Spec alone is
// insufficient because the actual repository may have drifted or been replaced.
func (id projectID) origin(repo *api.GitRepository) string {
	show := repo.Status.ShowOutput
	provider := repo.Spec.ProviderRef
	if provider.Namespace == "" {
		provider.Namespace = repo.Namespace
	}
	if id.provider.Namespace == "" {
		id.provider.Namespace = id.namespace
	}
	if show == nil || repo.GetPaused() || provider != id.provider || show.Name != repo.Spec.Name ||
		show.DatabaseName != id.DatabaseName() || show.SchemaName != id.SchemaName() || show.Origin != repo.Spec.Origin {
		return ""
	}
	u, err := url.Parse(show.Origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return show.Origin
}

func newAdapter(c client.Client, recorder record.EventRecorder) *reconciler.BaseAdapter[*api.DBTProject, readerService, *snowflake.DBTProjectObservation] {
	return &reconciler.BaseAdapter[*api.DBTProject, readerService, *snowflake.DBTProjectObservation]{
		ResourceNameVal:  "dbtproject",
		FinalizerNameVal: "snowplane.hupe1980.github.io/dbtproject",
		NewObjectFn:      func() *api.DBTProject { return &api.DBTProject{} },
		ServiceFactoryFn: reconciler.MakeServiceFactory(func(exec snowflake.SQLExecutor) readerService { return snowflake.NewDBTProjectClient(exec) }),
		PreReconcileFn: func(ctx context.Context, obj *api.DBTProject) error {
			obj.Status.DeploymentState, obj.Status.ObservedCommit, obj.Status.FullyQualifiedName = "", "", ""
			if err := obj.Spec.Validate(); err != nil {
				return err
			}
			db, err := refresolver.PreReconcileDatabaseRef(ctx, c, recorder, obj, obj.Namespace, obj.Spec.DatabaseRef, obj.Spec.DatabaseName, obj.Status.DatabaseName)
			if err != nil {
				return err
			}
			schema, err := refresolver.PreReconcileSchemaRef(ctx, c, recorder, obj, obj.Namespace, obj.Spec.SchemaRef, obj.Spec.SchemaName, obj.Status.SchemaName)
			if err != nil {
				return err
			}
			if scope, _, ok := snowflake.SplitSchemaIdentifier(schema); ok && scope != snowflake.ParseDatabaseNameFromFQN(db) {
				return errors.New("schema is outside the project database")
			}
			obj.Status.DatabaseName, obj.Status.SchemaName = db, schema
			return nil
		},
		SetupWatchesFn: refresolver.WatchScope(&api.DBTProject{}, &api.DBTProjectList{}, refresolver.On(&api.GitRepository{}, ".spec.repositoryRef.name", func(obj *api.DBTProject) []string {
			return refresolver.ReferenceKeys(obj.Namespace, &obj.Spec.RepositoryRef)
		})),
		BuildIdentifierFn: func(obj *api.DBTProject) (reconciler.Identifier, error) {
			return projectID{SchemaObjectIdentifier: identifier(obj), namespace: obj.Namespace, provider: obj.Spec.ProviderRef, repository: obj.Spec.RepositoryRef,
				expected: snowflake.DBTProjectExpectation{Runtime: obj.Spec.Runtime, Target: obj.Spec.Target, Commit: obj.Spec.Commit}}, nil
		},
		ObserveFn: func(ctx context.Context, svc readerService, raw reconciler.Identifier) (*reconciler.Observation[*snowflake.DBTProjectObservation], error) {
			id, err := reconciler.AssertIdentifier[projectID](raw)
			if err != nil {
				return nil, err
			}
			origin, err := refresolver.ResolveSourceRef(ctx, c, id.namespace, &id.repository, nil, func() *api.GitRepository { return &api.GitRepository{} }, api.GroupVersion.WithKind("GitRepository"), id.origin)
			if err != nil || origin == "" {
				return nil, snowflake.NewTerminalError(errors.New("the local GitRepository must be Ready with a matching HTTPS origin in the same provider and schema"))
			}
			expected := id.expected
			expected.Origin = origin
			detail, err := svc.Observe(ctx, id.SchemaObjectIdentifier, expected)
			if err != nil || detail == nil {
				reason := errors.New("cannot describe the dbt project, check its name, scope and MONITOR privilege")
				if snowflake.IsTerminalError(err) {
					return nil, snowflake.NewTerminalError(reason)
				}
				return nil, reason
			}
			return &reconciler.Observation[*snowflake.DBTProjectObservation]{Exists: true, Detail: detail}, nil
		},
		ApplyObservationFn: func(obj *api.DBTProject, obs *reconciler.Observation[*snowflake.DBTProjectObservation]) {
			obj.Status.FullyQualifiedName = identifier(obj).FullyQualifiedName()
			obj.Status.DeploymentState, obj.Status.ObservedCommit = obs.Detail.State, obs.Detail.Commit
		},
		ValidateImmutableFn: func(_ context.Context, obj *api.DBTProject) error { return obj.Spec.Validate() },
		DetectDriftFn: func(*api.DBTProject, *reconciler.Observation[*snowflake.DBTProjectObservation]) *drift.Result {
			return &drift.Result{}
		},
		TrackedParamsFn: func(*api.DBTProject) []string { return nil },
		// The framework requires CRUD hooks. Refuse every write even if a future
		// generic change were to bypass admission and observe-only dispatch.
		CreateFn: func(context.Context, readerService, *api.DBTProject, reconciler.Identifier) error { return errReadOnly },
		DropFn:   func(context.Context, readerService, reconciler.Identifier) error { return errReadOnly },
		AlterFn:  func(context.Context, readerService, reconciler.AlterOptions) error { return errReadOnly },
		BuildAlterOptsFn: func(context.Context, *api.DBTProject, reconciler.Identifier, *reconciler.Observation[*snowflake.DBTProjectObservation]) (reconciler.AlterOptions, error) {
			return nil, errReadOnly
		},
	}
}
