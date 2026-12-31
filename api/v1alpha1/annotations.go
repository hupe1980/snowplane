package v1alpha1

import "strings"

// Annotation and label keys used by Snowplane controllers and CRDs.
const (
	// AnnotationReconcileTrigger requests a new reconciliation when its value changes.
	AnnotationReconcileTrigger = "snowplane.hupe1980.github.io/reconcile-trigger"

	// AnnotationForceNew bypasses selected adapter checks. It does not cause
	// replacement or override CEL validation and binding checks.
	AnnotationForceNew = "snowplane.hupe1980.github.io/force-new"

	// AnnotationAllowDangerousGrant acknowledges restricted privileges or system roles.
	AnnotationAllowDangerousGrant = "snowplane.hupe1980.github.io/allow-dangerous-grant"

	// AnnotationCreationInitiated is an obsolete marker. It grants no authority.
	AnnotationCreationInitiated = "internal.snowplane.hupe1980.github.io/creation-initiated"

	// AnnotationLateInitialized indicates that omitted spec fields were
	// populated from an existing Snowflake resource during adoption. Set to
	// "true" for adopted resources.
	AnnotationLateInitialized = "internal.snowplane.hupe1980.github.io/late-initialized"

	// AnnotationAbandonOnDelete releases the finalizer without remote cleanup.
	AnnotationAbandonOnDelete = "snowplane.hupe1980.github.io/abandon-on-delete"

	// AnnotationForceDestroy marks a retired request for cascading deletion.
	// Reject new requests and permit removal during retention recovery.
	AnnotationForceDestroy = "snowplane.hupe1980.github.io/force-destroy"
)

// Label keys applied to CRD metadata (not CR annotations).
const (
	// LabelMaturity is the CRD label key for maturity classification.
	// Applied to CRD metadata.labels to indicate stability guarantees.
	// Valid values are "alpha", "beta", and "stable".
	LabelMaturity = "snowplane.hupe1980.github.io/maturity"

	// LabelExternalNameHash is a label applied to managed CRs containing a
	// truncated SHA-256 hex digest of the Snowflake fully-qualified name.
	// Use it to find candidate resources. Only the controller-owned Lease
	// arbitrates ownership within the installation.
	LabelExternalNameHash = "snowplane.hupe1980.github.io/external-name-hash"
)

// Maturity classification values.
const (
	// MaturityAlpha indicates an alpha-quality CRD with no stability guarantees.
	MaturityAlpha = "alpha"
)

// IsForceNew reports a request to skip adapter immutability validation.
func IsForceNew(annotations map[string]string) bool {
	return annotations[AnnotationForceNew] == "true"
}

// IsAbandonOnDelete reports a request to skip remote cleanup.
func IsAbandonOnDelete(annotations map[string]string) bool {
	return annotations[AnnotationAbandonOnDelete] == "true"
}

// IsForceDestroy detects the retired cascade request so it can be rejected.
func IsForceDestroy(annotations map[string]string) bool {
	return annotations[AnnotationForceDestroy] == "true"
}

// boolAnnotationKeys lists all annotations that accept boolean "true"/"false" values.
var boolAnnotationKeys = []string{
	AnnotationForceNew,
	AnnotationAbandonOnDelete,
	AnnotationForceDestroy,
	AnnotationAllowDangerousGrant,
}

// ambiguousBoolValues are values that look like booleans but are not the
// canonical "true" that the annotation helpers check for.
var ambiguousBoolValues = map[string]bool{
	"True": true, "TRUE": true,
	"yes": true, "Yes": true, "YES": true,
	"1":  true,
	"on": true, "On": true, "ON": true,
	"false": true, "False": true, "FALSE": true,
	"no": true, "No": true, "NO": true,
	"0":   true,
	"off": true, "Off": true, "OFF": true,
}

// AmbiguousBoolAnnotations returns a list of human-readable warnings for any
// annotation that has a boolean-like value other than the canonical "true".
// The reconciler can emit these as Warning events to alert users about
// annotations that silently have no effect.
func AmbiguousBoolAnnotations(annotations map[string]string) []string {
	var warnings []string

	for _, key := range boolAnnotationKeys {
		v, ok := annotations[key]
		if !ok || v == "true" || v == "" {
			continue
		}

		if ambiguousBoolValues[v] {
			// Extract short annotation name for readability (e.g. "force-new").
			short := key
			if idx := strings.LastIndex(key, "/"); idx >= 0 {
				short = key[idx+1:]
			}

			warnings = append(warnings, "annotation "+short+" has value \""+v+"\" which is ignored; only \"true\" is recognized")
		}
	}

	return warnings
}
