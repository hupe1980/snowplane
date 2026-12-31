package provider

import (
	"context"
	"errors"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/clientfactory"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
)

type sessionReporter interface {
	SessionIdentity(context.Context) (snowflake.SessionIdentity, error)
}

// VerifiedIdentity pins the measured locator and region across aliases and pool rotations.
func VerifiedIdentity(ctx context.Context, conn clientfactory.SnowflakeClient, pc *api.ProviderConfig) (*api.ProviderIdentity, error) {
	reporter, ok := conn.(sessionReporter)
	if !ok {
		// Only test transports lack a physical Snowflake connection.
		if pc.Spec.Delegation != nil || pc.Status.Identity != nil {
			return nil, errors.New("session identity is required")
		}
		return nil, nil
	}
	id, err := reporter.SessionIdentity(ctx)
	if err != nil || id.Account == "" || id.Region == "" || id.User == "" || id.Role == "" {
		return nil, errors.New("unable to verify provider session")
	}
	actual := api.ProviderIdentity{Account: id.Account, Region: id.Region}
	if pc.Status.Identity != nil && *pc.Status.Identity != actual {
		return nil, errors.New("provider identity changed, use a separate provider for a different account")
	}
	if d := pc.Spec.Delegation; d != nil && (d.AccountLocator != id.Account || d.Region != id.Region || pc.Spec.Role == "" || pc.Spec.Role != id.Role) {
		return nil, errors.New("session does not match the delegated account and role")
	}
	return &actual, nil
}

// A tenant may create one named Schema under a particular platform Database.
// The platform owns the provider and the UID pins. Namespace names can be reused.
func permitted(ctx context.Context, c client.Reader, pc *api.ProviderConfig, obj Resource, namespace string) (bool, error) {
	s := &pc.Spec
	if namespace == pc.Namespace {
		return s.Delegation == nil && (len(s.AllowedNamespaces) == 0 || s.IsNamespaceAllowed(namespace)), nil
	}
	d := s.Delegation
	schema, ok := obj.(*api.Schema)
	if d == nil || !ok || !s.IsNamespaceAllowed(namespace) || schema.Namespace != namespace || s.Role == "" ||
		d.NamespaceUID == "" || d.DatabaseUID == "" || d.DatabaseRef == "" || d.AccountLocator == "" || d.Region == "" ||
		len(s.AllowedRefNamespaces) != 1 || s.AllowedRefNamespaces[0] != pc.Namespace ||
		len(s.AllowedDatabases) != 1 || len(s.AllowedSchemas) != 1 || !simpleName(s.AllowedDatabases[0]) || !simpleName(schema.Spec.Name) ||
		s.AllowedSchemas[0] != s.AllowedDatabases[0]+"."+schema.Spec.Name ||
		!delegatedFields(schema.Spec) || schema.Spec.DatabaseName != nil || schema.Spec.DatabaseRef == nil || schema.Spec.DatabaseRef.Name != d.DatabaseRef ||
		schema.Spec.DatabaseRef.Namespace != pc.Namespace || schema.Spec.UseRole != nil || schema.GetDeletionPolicy() != api.DeletionPolicyOrphan ||
		schema.Spec.ManagementPolicies.AdoptionPolicy == api.AdoptionPolicyTypeAdopt || schema.Spec.ManagementPolicies.IsCreateOrAlter() {
		return false, nil
	}
	var ns corev1.Namespace
	if err := c.Get(ctx, client.ObjectKey{Name: namespace}, &ns); err != nil {
		return false, err
	}
	return ns.DeletionTimestamp.IsZero() && string(ns.UID) == d.NamespaceUID, nil
}

func simpleName(name string) bool { return name != "" && !strings.ContainsAny(name, ".*\"") }

// Build the permitted shape explicitly so future Schema options default to denied.
func delegatedFields(s api.SchemaSpec) bool {
	return s == (api.SchemaSpec{CommonSpec: s.CommonSpec, Name: s.Name, DatabaseRef: s.DatabaseRef, Comment: s.Comment})
}
