// Package refresolver provides a centralized reference resolver for cross-resource
// dependency management in Snowplane controllers.
package refresolver

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/utils/conditions"
)

// contextKey is an unexported type for context keys in this package.
type contextKey struct{ name string }

// allowedRefNamespacesKey is the context key for AllowedRefNamespaces.
var allowedRefNamespacesKey = &contextKey{"allowedRefNamespaces"}

// WithAllowedRefNamespaces returns a child context carrying the ProviderConfig's
// AllowedRefNamespaces restriction. This is injected by the generic reconciler
// before PreReconcile so that all ref-resolution functions automatically enforce
// the restriction without requiring signature changes in adapters.
func WithAllowedRefNamespaces(ctx context.Context, namespaces []string) context.Context {
	return context.WithValue(ctx, allowedRefNamespacesKey, namespaces)
}

// AllowedRefNamespacesFromContext extracts the AllowedRefNamespaces from context.
// Returns nil for local-only references.
func AllowedRefNamespacesFromContext(ctx context.Context) []string {
	v, _ := ctx.Value(allowedRefNamespacesKey).([]string)
	return v
}

// ErrReferenceNotFound indicates the referenced resource does not exist.
var ErrReferenceNotFound = errors.New("referenced resource not found")

// ErrReferenceNotReady indicates the referenced resource exists but is not Ready.
var ErrReferenceNotReady = errors.New("referenced resource is not ready")

// ErrNeitherRefNorNameSet indicates neither a reference nor a raw name was provided.
var ErrNeitherRefNorNameSet = errors.New("neither ref nor name is set")

// ErrRefNamespaceNotAllowed indicates a cross-namespace reference targets a
// namespace not permitted by the ProviderConfig's AllowedRefNamespaces.
var ErrRefNamespaceNotAllowed = errors.New("cross-namespace reference not allowed")

// ValidateRefNamespace checks whether a cross-namespace reference is permitted.
// sourceNamespace is the namespace of the referencing resource.
// targetNamespace is the namespace being referenced (may be empty for same-ns refs).
// allowedRefNamespaces is the ProviderConfig's AllowedRefNamespaces list.
// Returns nil if the reference is allowed, or ErrRefNamespaceNotAllowed if denied.
func ValidateRefNamespace(sourceNamespace, targetNamespace string, allowedRefNamespaces []string) error {
	policy := snowplanev1alpha1.ProviderConfigSpec{AllowedRefNamespaces: allowedRefNamespaces}
	if policy.IsRefNamespaceAllowed(sourceNamespace, targetNamespace) {
		return nil
	}
	return fmt.Errorf("%w: namespace %q is not in allowedRefNamespaces", ErrRefNamespaceNotAllowed, targetNamespace)
}

// ReferableObject is a Kubernetes object that exposes conditions and a
// fully qualified Snowflake name in its status.
type ReferableObject interface {
	client.Object
	conditions.ConditionedObject
	GetFullyQualifiedName() string
}

// A previous generation can remain Ready while a parent update is pending.
// References must wait for the current spec and stop resolving at deletion.
func readyForReference(obj ConditionedClientObject) bool {
	ready := conditions.Get(obj, snowplanev1alpha1.TypeReady)
	return obj.GetDeletionTimestamp().IsZero() && ready != nil &&
		ready.Status == metav1.ConditionTrue && ready.ObservedGeneration == obj.GetGeneration()
}

// ResolveLocalRef looks up a managed resource by name in the given namespace,
// checks that it is Ready, and returns its fullyQualifiedName from status.
// If refNamespace is non-empty, it overrides the default namespace for
// cross-namespace references (T-1: enterprise platform/project-team model).
// Cross-namespace references are validated against the ProviderConfig's
// AllowedRefNamespaces restriction carried in ctx (H3).
//
// The factory function creates an empty instance of the correct Go type.
func ResolveLocalRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	name string,
	refNamespace string,
	factory func() ReferableObject,
) (string, error) {
	// H3: Validate cross-namespace reference against AllowedRefNamespaces from context.
	if err := ValidateRefNamespace(namespace, refNamespace, AllowedRefNamespacesFromContext(ctx)); err != nil {
		return "", err
	}

	obj := factory()

	// Cross-namespace override: if the ref carries an explicit namespace, use it.
	ns := namespace
	if refNamespace != "" {
		ns = refNamespace
	}

	key := types.NamespacedName{
		Namespace: ns,
		Name:      name,
	}

	if err := c.Get(ctx, key, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%w: %s %q in namespace %q", ErrReferenceNotFound, obj.GetObjectKind().GroupVersionKind().Kind, name, ns)
		}

		return "", fmt.Errorf("fetching reference %q: %w", name, err)
	}

	if !readyForReference(obj) || !verifyReference(ctx, obj) {
		return "", fmt.Errorf("%w: %s %q in namespace %q", ErrReferenceNotReady, obj.GetObjectKind().GroupVersionKind().Kind, name, ns)
	}

	fqn := obj.GetFullyQualifiedName()
	if fqn == "" {
		return "", fmt.Errorf("%w: %s %q has empty fullyQualifiedName", ErrReferenceNotReady, obj.GetObjectKind().GroupVersionKind().Kind, name)
	}

	return fqn, nil
}

// ResolveDatabaseRef resolves a ObjectReference to a Database CR, returning
// the Snowflake fully qualified database name.
func ResolveDatabaseRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.ObjectReference,
) (string, error) {
	return ResolveLocalRef(ctx, c, namespace, ref.Name, ref.Namespace, func() ReferableObject {
		db := &snowplanev1alpha1.Database{}
		db.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   snowplanev1alpha1.GroupVersion.Group,
			Version: snowplanev1alpha1.GroupVersion.Version,
			Kind:    "Database",
		})

		return db
	})
}

// ResolveTableRef resolves a ObjectReference to a Table CR, returning
// the Snowflake fully qualified table name (e.g. "DB"."SCHEMA"."TABLE").
func ResolveTableRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.ObjectReference,
) (string, error) {
	return ResolveLocalRef(ctx, c, namespace, ref.Name, ref.Namespace, func() ReferableObject {
		t := &snowplanev1alpha1.Table{}
		t.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   snowplanev1alpha1.GroupVersion.Group,
			Version: snowplanev1alpha1.GroupVersion.Version,
			Kind:    "Table",
		})

		return t
	})
}

// ResolveSchemaRef resolves a ObjectReference to a Schema CR, returning
// the Snowflake fully qualified schema name (e.g. "DB"."SCHEMA").
func ResolveSchemaRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.ObjectReference,
) (string, error) {
	return ResolveLocalRef(ctx, c, namespace, ref.Name, ref.Namespace, func() ReferableObject {
		s := &snowplanev1alpha1.Schema{}
		s.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   snowplanev1alpha1.GroupVersion.Group,
			Version: snowplanev1alpha1.GroupVersion.Version,
			Kind:    "Schema",
		})

		return s
	})
}

// ResolveAccountRoleRef resolves a ObjectReference to an AccountRole CR,
// returning the Snowflake role name from the CR's fullyQualifiedName.
func ResolveAccountRoleRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.ObjectReference,
) (string, error) {
	return ResolveLocalRef(ctx, c, namespace, ref.Name, ref.Namespace, func() ReferableObject {
		r := &snowplanev1alpha1.AccountRole{}
		r.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   snowplanev1alpha1.GroupVersion.Group,
			Version: snowplanev1alpha1.GroupVersion.Version,
			Kind:    "AccountRole",
		})

		return r
	})
}

// ResolveDatabaseRoleRef resolves a ObjectReference to a DatabaseRole CR,
// returning the Snowflake fully qualified database role name.
func ResolveDatabaseRoleRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.ObjectReference,
) (string, error) {
	return ResolveLocalRef(ctx, c, namespace, ref.Name, ref.Namespace, func() ReferableObject {
		r := &snowplanev1alpha1.DatabaseRole{}
		r.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   snowplanev1alpha1.GroupVersion.Group,
			Version: snowplanev1alpha1.GroupVersion.Version,
			Kind:    "DatabaseRole",
		})

		return r
	})
}

// ResolveUserRef resolves a ObjectReference to a User CR,
// returning the Snowflake user name from the CR's fullyQualifiedName.
func ResolveUserRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.ObjectReference,
) (string, error) {
	return ResolveLocalRef(ctx, c, namespace, ref.Name, ref.Namespace, func() ReferableObject {
		u := &snowplanev1alpha1.User{}
		u.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   snowplanev1alpha1.GroupVersion.Group,
			Version: snowplanev1alpha1.GroupVersion.Version,
			Kind:    "User",
		})

		return u
	})
}

// ResolveSecretKeyRef reads the value at the specified key from a Kubernetes Secret.
// Object reference grants never permit cross-namespace Secret access.
func ResolveSecretKeyRef(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref snowplanev1alpha1.SecretKeyReference,
) (string, error) {
	// H3: Validate cross-namespace reference from context.
	if err := ValidateRefNamespace(namespace, ref.Namespace, nil); err != nil {
		return "", err
	}

	secretNS := ref.Namespace
	if secretNS == "" {
		secretNS = namespace
	}

	secret := &corev1.Secret{}
	key := types.NamespacedName{
		Namespace: secretNS,
		Name:      ref.Name,
	}

	if err := c.Get(ctx, key, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%w: Secret %q in namespace %q", ErrReferenceNotFound, ref.Name, secretNS)
		}

		return "", fmt.Errorf("fetching Secret %q: %w", ref.Name, err)
	}

	data, ok := secret.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("%w: Secret %q does not contain key %q", ErrReferenceNotFound, ref.Name, ref.Key)
	}

	return string(data), nil
}

// ResolveDatabaseSource resolves the database identifier from either a DatabaseRef (CR
// reference) or a raw DatabaseName string. Exactly one must be non-nil.
// When databaseName is used, it is passed through as a simple Snowflake identifier.
func ResolveDatabaseSource(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref *snowplanev1alpha1.ObjectReference,
	rawName *string,
) (string, error) {
	if ref != nil {
		return ResolveDatabaseRef(ctx, c, namespace, *ref)
	}

	if rawName != nil && *rawName != "" {
		return *rawName, nil
	}

	return "", ErrNeitherRefNorNameSet
}

// ResolveSchemaSource resolves the schema identifier from either a SchemaRef (CR
// reference) or a raw SchemaName string. Exactly one must be non-nil.
// When schemaName is used, it should be a simple identifier (e.g. "PUBLIC").
// The controller constructs the FQN from databaseName + schemaName + name.
func ResolveSchemaSource(
	ctx context.Context,
	c client.Client,
	namespace string,
	ref *snowplanev1alpha1.ObjectReference,
	rawName *string,
) (string, error) {
	if ref != nil {
		return ResolveSchemaRef(ctx, c, namespace, *ref)
	}

	if rawName != nil && *rawName != "" {
		return *rawName, nil
	}

	return "", ErrNeitherRefNorNameSet
}

// SourceName returns a human-readable display name for log/event messages
// describing whether a reference or an inline name is used. It works for
// both database and schema references (R9-5).
func SourceName(ref *snowplanev1alpha1.ObjectReference, name *string) string {
	if ref != nil {
		return fmt.Sprintf("%q (ref)", ref.Name)
	}

	if name != nil {
		return fmt.Sprintf("%q (inline)", *name)
	}

	return "<unset>"
}

// ResolveSourceRef resolves a reference to any named Snowflake object.
// When ref is set, it fetches the CR by name (with cross-namespace support),
// checks it is Ready, and returns the value from extractName (typically spec.name).
// When rawName is set, it is returned as-is. Exactly one of ref or rawName must be non-nil.
// Cross-namespace references are validated against AllowedRefNamespaces from ctx (H3).
func ResolveSourceRef[T interface {
	client.Object
	conditions.ConditionedObject
}](
	ctx context.Context,
	c client.Client,
	namespace string,
	ref *snowplanev1alpha1.ObjectReference,
	rawName *string,
	newObj func() T,
	gvk schema.GroupVersionKind,
	extractName func(T) string,
) (string, error) {
	if ref != nil {
		// H3: Validate cross-namespace reference from context.
		if err := ValidateRefNamespace(namespace, ref.Namespace, AllowedRefNamespacesFromContext(ctx)); err != nil {
			return "", err
		}

		obj := newObj()
		obj.GetObjectKind().SetGroupVersionKind(gvk)

		// Cross-namespace: use ref.Namespace if set, else fallback to resource namespace.
		ns := namespace
		if ref.Namespace != "" {
			ns = ref.Namespace
		}

		key := types.NamespacedName{Namespace: ns, Name: ref.Name}
		if err := c.Get(ctx, key, obj); err != nil {
			if apierrors.IsNotFound(err) {
				return "", fmt.Errorf("%w: %s %q in namespace %q", ErrReferenceNotFound, gvk.Kind, ref.Name, ns)
			}

			return "", fmt.Errorf("fetching %s reference %q: %w", gvk.Kind, ref.Name, err)
		}

		if !readyForReference(obj) || !verifyReference(ctx, obj) {
			return "", fmt.Errorf("%w: %s %q in namespace %q", ErrReferenceNotReady, gvk.Kind, ref.Name, ns)
		}

		return extractName(obj), nil
	}

	if rawName != nil && *rawName != "" {
		return *rawName, nil
	}

	return "", ErrNeitherRefNorNameSet
}
