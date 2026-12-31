package roleassignment

import (
	"context"
	"fmt"

	"k8s.io/client-go/tools/record"
	sigs "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/controller/refresolver"
	"github.com/hupe1980/snowplane/internal/drift"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

const (
	accountRoleAssignmentFinalizer = "snowplane.hupe1980.github.io/accountroleassignment"
)

// Field index keys for AccountRoleAssignment cross-resource watches.
const (
	araIndexRoleRef   = ".ara.refs.roleRef.name"
	araIndexToUserRef = ".ara.refs.toUserRef.name"
)

// accountRoleAssignmentAdapter implements reconciler.ResourceAdapter for AccountRoleAssignment.
type accountRoleAssignmentAdapter struct {
	client     sigs.Client
	recorder   record.EventRecorder
	newService ServiceFactory
}

var _ reconciler.ResourceAdapter[*snowplanev1alpha1.AccountRoleAssignment, Service, *snowflake.RoleAssignmentObservation] = (*accountRoleAssignmentAdapter)(nil)

func (a *accountRoleAssignmentAdapter) ResourceName() string { return "accountroleassignment" }
func (a *accountRoleAssignmentAdapter) FinalizerName() string {
	return accountRoleAssignmentFinalizer
}

func (a *accountRoleAssignmentAdapter) NewObject() *snowplanev1alpha1.AccountRoleAssignment {
	return &snowplanev1alpha1.AccountRoleAssignment{}
}

func (a *accountRoleAssignmentAdapter) ServiceFromClient(ctx context.Context, sfClient SnowflakeClient, useRole string) (Service, func(context.Context), error) {
	return a.newService(ctx, sfClient, useRole)
}

// PreReconcile resolves optional CR references.
func (a *accountRoleAssignmentAdapter) PreReconcile(ctx context.Context, obj *snowplanev1alpha1.AccountRoleAssignment) error {
	logger := log.FromContext(ctx)
	hasRefs := false

	// Resolve RoleRef → RoleName.
	if ref := obj.Spec.RoleRef; ref != nil {
		hasRefs = true

		name, err := refresolver.ResolveAccountRoleRef(ctx, a.client, obj.Namespace, *ref)
		if err != nil {
			return refresolver.HandleRefError(ctx, obj, a.recorder, "AccountRole", ref.Name, err)
		}

		obj.Spec.RoleName = &name
		obj.Spec.RoleRef = nil
	}

	// Resolve ToRoleRef → ToRole.
	if ref := obj.Spec.ToRoleRef; ref != nil {
		hasRefs = true

		name, err := refresolver.ResolveAccountRoleRef(ctx, a.client, obj.Namespace, *ref)
		if err != nil {
			return refresolver.HandleRefError(ctx, obj, a.recorder, "AccountRole", ref.Name, err)
		}

		obj.Spec.ToRole = &name
		obj.Spec.ToRoleRef = nil
	}

	// Resolve ToUserRef → ToUser.
	if ref := obj.Spec.ToUserRef; ref != nil {
		hasRefs = true

		name, err := refresolver.ResolveUserRef(ctx, a.client, obj.Namespace, *ref)
		if err != nil {
			return refresolver.HandleRefError(ctx, obj, a.recorder, "User", ref.Name, err)
		}

		obj.Spec.ToUser = &name
		obj.Spec.ToUserRef = nil
	}

	if hasRefs {
		conditions.SetReferencesResolved(obj, "all references resolved")
		logger.V(1).Info("accountroleassignment references resolved")
	}

	return nil
}

// BuildIdentifier constructs a RoleAssignmentIdentifier from the spec.
func (a *accountRoleAssignmentAdapter) BuildIdentifier(obj *snowplanev1alpha1.AccountRoleAssignment) (reconciler.Identifier, error) {
	grantedTo, granteeName := resolveAccountTarget(obj)
	if grantedTo == "" || granteeName == "" {
		return nil, fmt.Errorf("exactly one of toRole, toRoleRef, toUser, or toUserRef must be set")
	}

	return snowflake.RoleAssignmentIdentifier{
		RoleName:       derefStr(obj.Spec.RoleName),
		IsDatabaseRole: false,
		GrantedTo:      grantedTo,
		GranteeName:    granteeName,
	}, nil
}

// SetupWatches configures field indexers and cross-resource watches.
func (a *accountRoleAssignmentAdapter) SetupWatches() reconciler.SetupWatchesFunc {
	return refresolver.Watch(&snowplanev1alpha1.AccountRoleAssignment{}, &snowplanev1alpha1.AccountRoleAssignmentList{},
		refresolver.On(&snowplanev1alpha1.AccountRole{}, araIndexRoleRef, func(o *snowplanev1alpha1.AccountRoleAssignment) []string {
			return refresolver.ReferenceKeys(o.Namespace, o.Spec.RoleRef, o.Spec.ToRoleRef)
		}),
		refresolver.On(&snowplanev1alpha1.User{}, araIndexToUserRef, func(o *snowplanev1alpha1.AccountRoleAssignment) []string {
			return refresolver.ReferenceKeys(o.Namespace, o.Spec.ToUserRef)
		}),
	)
}

// Observe queries Snowflake for the current state.
func (a *accountRoleAssignmentAdapter) Observe(ctx context.Context, svc Service, id reconciler.Identifier) (*reconciler.Observation[*snowflake.RoleAssignmentObservation], error) {
	return roleAssignmentObserve(ctx, svc, id)
}

// Create grants the role in Snowflake.
func (a *accountRoleAssignmentAdapter) Create(ctx context.Context, svc Service, obj *snowplanev1alpha1.AccountRoleAssignment, _ reconciler.Identifier) error {
	opts := snowflake.GrantRoleOptions{
		RoleName:       derefStr(obj.Spec.RoleName),
		IsDatabaseRole: false,
		ToRole:         derefStr(obj.Spec.ToRole),
		ToUser:         derefStr(obj.Spec.ToUser),
	}

	return svc.GrantRole(ctx, opts)
}

// Alter is a no-op for role assignments — they are immutable.
func (a *accountRoleAssignmentAdapter) Alter(_ context.Context, _ Service, _ reconciler.AlterOptions) error {
	return nil
}

// Drop revokes the role assignment.
func (a *accountRoleAssignmentAdapter) Drop(ctx context.Context, svc Service, id reconciler.Identifier) error {
	return roleAssignmentDrop(ctx, svc, id)
}

// ValidateImmutableFields checks immutability.
func (a *accountRoleAssignmentAdapter) ValidateImmutableFields(_ context.Context, obj *snowplanev1alpha1.AccountRoleAssignment) error {
	if reconciler.ShouldSkipImmutableValidation(obj) {
		return nil
	}

	// Role assignments are fully immutable — CEL rules enforce this on all fields.
	// No additional runtime validation needed beyond what CEL provides.
	return nil
}

// BuildAlterOptions returns no-change options since role assignments don't support ALTER.
func (a *accountRoleAssignmentAdapter) BuildAlterOptions(_ context.Context, _ *snowplanev1alpha1.AccountRoleAssignment, _ reconciler.Identifier, _ *reconciler.Observation[*snowflake.RoleAssignmentObservation]) (reconciler.AlterOptions, error) {
	return roleAssignmentAlterOptions{}, nil
}

// ApplyObservation maps the observation into the CR's status.
func (a *accountRoleAssignmentAdapter) ApplyObservation(obj *snowplanev1alpha1.AccountRoleAssignment, obs *reconciler.Observation[*snowflake.RoleAssignmentObservation]) {
	raObs := obs.Detail
	if raObs.ShowOutput != nil {
		grantedTo, granteeName := resolveAccountTarget(obj)
		id := snowflake.RoleAssignmentIdentifier{
			RoleName:       derefStr(obj.Spec.RoleName),
			IsDatabaseRole: false,
			GrantedTo:      grantedTo,
			GranteeName:    granteeName,
		}
		obj.Status.FullyQualifiedName = id.FullyQualifiedName()
		obj.Status.ShowOutput = applyRoleAssignmentShowOutput(raObs)
	}
}

// ComputeTrackedParameters returns nil — role assignments don't track parameters.
func (a *accountRoleAssignmentAdapter) ComputeTrackedParameters(_ *snowplanev1alpha1.AccountRoleAssignment) []string {
	return nil
}

// DetectDrift compares spec vs observation.
func (a *accountRoleAssignmentAdapter) DetectDrift(obj *snowplanev1alpha1.AccountRoleAssignment, obs *reconciler.Observation[*snowflake.RoleAssignmentObservation]) *drift.Result {
	grantedTo, granteeName := resolveAccountTarget(obj)
	return detectRoleAssignmentDrift(grantedTo, granteeName, obs.Detail)
}

// resolveAccountTarget determines the grantedTo category and grantee name from the spec.
func resolveAccountTarget(obj *snowplanev1alpha1.AccountRoleAssignment) (grantedTo, granteeName string) {
	if obj.Spec.ToRole != nil {
		return "ROLE", *obj.Spec.ToRole
	}

	if obj.Spec.ToUser != nil {
		return "USER", *obj.Spec.ToUser
	}

	return "", ""
}
