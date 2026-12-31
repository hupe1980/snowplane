//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	sf "github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/controller/reconciler"
	"github.com/hupe1980/snowplane/internal/controller/warehouse"
	"github.com/hupe1980/snowplane/internal/provider"
	"github.com/hupe1980/snowplane/internal/ratelimit"
	"github.com/hupe1980/snowplane/internal/testutil"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

const rolloutPrefix = "rollout-"

// Drive the real controller one pass at a time. The Kubernetes API, status
// conflicts and Lease operations are real. Only the Snowflake services are local.
type accountManager struct {
	ctrl.Manager
	reader client.Reader
}

func (m accountManager) GetAPIReader() client.Reader { return m.reader }

type accountReads struct {
	client.Reader
	reads int
}

func (c *accountReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c.reads++
	return c.Reader.Get(ctx, key, obj, opts...)
}

type warehouseAccount struct {
	mockSnowflakeClient
	locator                      string
	objects                      map[string]string
	interrupt                    func()
	reads, creates, edits, drops int
}

func (a *warehouseAccount) SessionIdentity(context.Context) (sf.SessionIdentity, error) {
	return sf.SessionIdentity{Account: a.locator, Region: "AWS_EU_CENTRAL_1", Role: "SYSADMIN", User: "BOT"}, nil
}

func (a *warehouseAccount) Observe(_ context.Context, id sf.AccountObjectIdentifier) (*sf.WarehouseObservation, error) {
	a.reads++
	if f := a.interrupt; f != nil {
		a.interrupt = nil
		f()
	}
	comment, ok := a.objects[id.Name()]
	if !ok {
		return &sf.WarehouseObservation{}, nil
	}
	return warehouseObservation(id.Name(), comment, "SYSADMIN"), nil
}

func (a *warehouseAccount) Create(_ context.Context, o sf.CreateWarehouseOptions) error {
	a.creates++
	if _, ok := a.objects[o.Name.Name()]; ok {
		return sf.ErrObjectAlreadyExists
	}
	a.objects[o.Name.Name()] = ""
	return nil
}

func (a *warehouseAccount) Alter(_ context.Context, o sf.AlterWarehouseOptions) error {
	a.edits++
	if o.Comment != nil {
		a.objects[o.Name.Name()] = *o.Comment
	}
	return nil
}

func (a *warehouseAccount) Drop(_ context.Context, id sf.AccountObjectIdentifier) error {
	a.drops++
	delete(a.objects, id.Name())
	return nil
}

func TestAccountBoundariesAtDispatch(t *testing.T) {
	ctx := t.Context()
	manager, err := ctrl.NewManager(testEnv.Config, ctrl.Options{Scheme: k8sClient.Scheme(), Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0", Controller: config.Controller{SkipNameValidation: testutil.Ptr(true)}})
	require.NoError(t, err)
	reads := &accountReads{Reader: k8sClient}
	sandbox := &warehouseAccount{locator: "SANDBOX1", objects: map[string]string{}}
	prod := &warehouseAccount{locator: "PROD1", objects: map[string]string{}}
	connections := 0
	factory := clientfactory.NewTestClientFactoryWithFn(func(_ context.Context, cfg sf.Config) (clientfactory.SnowflakeClient, error) {
		connections++
		if cfg.Account == "production" {
			return prod, nil
		}
		require.Contains(t, []string{"test", "alias"}, cfg.Account)
		return sandbox, nil
	})
	defer factory.Close()
	r := warehouse.NewReconcilerWithServiceFactory(k8sClient, factory, record.NewFakeRecorder(200), ratelimit.New(ratelimit.Options{}), func(_ context.Context, conn warehouse.SnowflakeClient, _ string) (warehouse.Service, func(context.Context), error) {
		return conn.(*warehouseAccount), nil, nil
	})
	require.NoError(t, r.Setup(reconciler.SetupConfig{Manager: accountManager{manager, reads}, ClaimNamespace: testNamespace, AlphaEnabled: true, MaxConcurrentReconciles: 1}))

	type target struct {
		wh     *api.Warehouse
		pc     *api.ProviderConfig
		secret *core.Secret
	}
	verify := func(pc *api.ProviderConfig) {
		setTestCredentialVersion(pc)
		conditions.SetReady(pc, "verified")
		pc.Status.ObservedGeneration = pc.Generation
		require.NoError(t, k8sClient.Status().Update(ctx, pc))
	}
	newTarget := func(team, account string, a *warehouseAccount) target {
		ns := &core.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: rolloutPrefix}}
		require.NoError(t, k8sClient.Create(ctx, ns))
		secret := testutil.NewTestSecret(ns.Name)
		require.NoError(t, k8sClient.Create(ctx, secret))
		pc := testutil.NewTestPC(ns.Name)
		pc.Spec.Account = account
		require.NoError(t, k8sClient.Create(ctx, pc))
		pc.Status.Identity = &api.ProviderIdentity{Account: a.locator, Region: "AWS_EU_CENTRAL_1"}
		verify(pc)
		wh := newTestWarehouse("compute", team)
		wh.Namespace = ns.Name
		wh.Spec.DeletionPolicy = api.DeletionPolicyDelete
		if account == "alias" {
			wh.Spec.ManagementPolicies.AdoptionPolicy = api.AdoptionPolicyTypeAdopt
		}
		require.NoError(t, k8sClient.Create(ctx, wh))
		return target{wh, pc, secret}
	}
	pass := func(target target) error {
		key := client.ObjectKeyFromObject(target.wh)
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		// Never unmarshal into a previous observation that has omitted fields.
		var current api.Warehouse
		if e := k8sClient.Get(ctx, key, &current); e == nil {
			*target.wh = current
		} else {
			require.NoError(t, client.IgnoreNotFound(e))
		}
		return err
	}
	ready := func(target target) {
		for range 5 {
			require.NoError(t, pass(target))
			if conditions.IsTrue(target.wh, api.TypeReady) && conditions.IsTrue(target.wh, api.TypeSynced) && target.wh.Status.ObservedGeneration == target.wh.Generation {
				require.NotNil(t, target.wh.Status.Binding)
				require.Equal(t, api.BindingManaged, target.wh.Status.Binding.Phase)
				require.Equal(t, target.pc.Status.CredentialVersion, target.wh.Status.Source.CredentialVersion)
				return
			}
		}
		t.Fatalf("target did not settle: %+v", target.wh.Status.Conditions)
	}
	orders := newTarget("ORDERS", "test", sandbox)
	live := newTarget("ORDERS", "production", prod)
	billing := newTarget("BILLING", "test", sandbox)
	billingLive := newTarget("BILLING", "production", prod)
	// Rotate between observation and each dispatch. Even with unchanged Secret
	// data, the in-progress pass must stop and a fresh pass must wait for verification.
	interrupt := func(phase string) {
		before := sandbox.creates + sandbox.edits + sandbox.drops
		sandbox.interrupt = func() {
			orders.secret.Labels = map[string]string{"rotation": phase}
			require.NoError(t, k8sClient.Update(ctx, orders.secret))
		}
		var blocked error
		for range 3 {
			if blocked = pass(orders); blocked != nil {
				break
			}
		}
		require.ErrorIs(t, blocked, provider.ErrProviderConfigNotReady)
		require.Nil(t, sandbox.interrupt)
		require.ErrorIs(t, pass(orders), provider.ErrProviderConfigNotReady)
		require.Equal(t, before, sandbox.creates+sandbox.edits+sandbox.drops)
		require.False(t, conditions.IsTrue(orders.wh, api.TypeReady))
		ready(live)
		ready(billing)
		ready(billingLive)
		verify(orders.pc)
	}
	interrupt("create")
	require.Nil(t, orders.wh.Status.Binding)
	ready(orders)
	require.Equal(t, 2, sandbox.creates)
	require.Equal(t, 2, prod.creates)
	require.NotEqual(t, orders.wh.Status.Binding.Account, live.wh.Status.Binding.Account)

	beforeConnections, readCount, objectReads := connections, reads.reads, sandbox.reads
	ready(orders)
	require.Equal(t, beforeConnections, connections)
	require.Equal(t, 1, sandbox.reads-objectReads)
	require.Equal(t, 2, reads.reads-readCount, "one provider and one credential lookup per unchanged reconcile")
	t.Logf("steady state: %d policy reads, one warehouse observation, no reconnect", reads.reads-readCount)

	alias := newTarget("ORDERS", "alias", sandbox)
	for range 3 {
		require.NoError(t, pass(alias))
		if c := conditions.Get(alias.wh, api.TypeReady); c != nil && c.Reason == api.ReasonConflictDetected {
			break
		}
	}
	require.Equal(t, api.ReasonConflictDetected, conditions.Get(alias.wh, api.TypeReady).Reason)
	require.Nil(t, alias.wh.Status.Binding)
	require.NoError(t, k8sClient.Delete(ctx, alias.wh))
	require.NoError(t, pass(alias))
	require.Zero(t, sandbox.drops)
	orders.wh.Spec.Comment = new("sandbox only")
	require.NoError(t, k8sClient.Update(ctx, orders.wh))
	interrupt("update")
	require.Equal(t, api.BindingManaged, orders.wh.Status.Binding.Phase)
	ready(orders)
	require.Equal(t, "sandbox only", sandbox.objects["ORDERS"])
	require.Equal(t, 1, sandbox.edits)
	require.NoError(t, k8sClient.Delete(ctx, orders.wh))
	interrupt("cleanup")
	require.NotEmpty(t, orders.wh.Finalizers)
	require.Equal(t, api.BindingManaged, orders.wh.Status.Binding.Phase)
	require.NoError(t, pass(orders))
	require.True(t, isDeleted(client.ObjectKeyFromObject(orders.wh), orders.wh))
	require.Equal(t, 1, sandbox.drops)
	require.Equal(t, map[string]string{"BILLING": ""}, sandbox.objects)
	require.Equal(t, map[string]string{"BILLING": "", "ORDERS": ""}, prod.objects)
	require.Zero(t, prod.edits+prod.drops)
	t.Logf("sandbox observe/create/update/delete: %d/%d/%d/%d, production: %d/%d/%d/%d", sandbox.reads, sandbox.creates, sandbox.edits, sandbox.drops, prod.reads, prod.creates, prod.edits, prod.drops)
}
