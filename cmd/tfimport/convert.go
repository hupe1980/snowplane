package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	kjson "sigs.k8s.io/json"
	"sigs.k8s.io/yaml"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

var (
	nonDNS     = regexp.MustCompile(`[^a-z0-9]+`)
	quotedName = regexp.MustCompile(`^"(?:[^"]|"")+"$`)
)

// Components are passed to Snowplane as names. Its SQL builders supply quotes.
func identifier(value any) (string, bool) {
	s, ok := value.(string)
	if !ok {
		return "", false
	}
	if strings.Contains(s, `"`) {
		if !quotedName.MatchString(s) {
			return "", false
		}
		s = strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	if s == "" || strings.TrimSpace(s) != s || strings.Contains(s, ".") || strings.IndexFunc(s, unicode.IsControl) >= 0 || utf8.RuneCountInString(s) > 255 {
		return "", false
	}
	return s, true
}

func objectName(identity []string) string {
	name := nonDNS.ReplaceAllString(strings.ToLower(strings.Join(identity, "-")), "-")
	return strings.Trim(name, "-")
}

func convert(resourceType string, attrs map[string]any, opts options) ([]target, string) {
	if resourceType == grantType {
		return grants(attrs, opts)
	}
	var spec interface{ Validate() error }
	var kind string
	switch resourceType {
	case databaseType:
		kind = "Database"
		spec = &api.DatabaseSpec{}
	case schemaType:
		kind = "Schema"
		spec = &api.SchemaSpec{}
	case warehouseType:
		kind = "Warehouse"
		spec = &api.WarehouseSpec{}
	default:
		return nil, "unsupportedResource"
	}
	name, ok := identifier(attrs["name"])
	if !ok {
		return nil, "invalidName"
	}
	identity := []string{name}
	var parent string
	fields := map[string]any{"name": name}
	if resourceType == schemaType {
		parent, ok = identifier(attrs["database"])
		if !ok {
			return nil, "missingDatabase"
		}
		identity = []string{parent, name}
		fields["databaseRef"] = api.ObjectReference{Name: objectName(identity[:1])}
	}

	// The provider's displayed fully qualified identifier, when present,
	// must describe the same target as its individual components.
	if fqn := attrs["fully_qualified_name"]; fqn != nil {
		parts := make([]string, len(identity))
		for i, s := range identity {
			parts[i] = `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
		}
		if fqn != strings.Join(parts, ".") && fqn != strings.Join(identity, ".") {
			return nil, "identifierMismatch"
		}
	}
	for _, key := range slices.Sorted(maps.Keys(attrs)) {
		value := attrs[key]
		if value == nil || computed(key) || key == "name" || resourceType == schemaType && key == "database" {
			continue
		}
		field, normalized, ok := mappedField(resourceType, key, value)
		if !ok {
			return nil, "unsupportedAttribute"
		}
		if normalized != nil {
			fields[field] = normalized
		}
	}
	if comment, ok := fields["comment"].(string); ok && utf8.RuneCountInString(comment) > 10000 {
		return nil, "invalidSpec"
	}
	if suspend, ok := fields["autoSuspend"].(int64); ok && suspend > 0 && suspend < 60 {
		return nil, "invalidSpec"
	}

	obj, reason := typedTarget(kind, identity, parent, fields, spec, opts)
	if reason != "" {
		return nil, reason
	}
	return []target{obj}, ""
}

func computed(key string) bool {
	switch key {
	case "id", "fully_qualified_name", "parameters", "show_output", "describe_output", "timeouts":
		return true
	default:
		return false
	}
}

// Reject unrecognized settings instead of copying arbitrary provider attributes
// into the Kubernetes payload. The current provider uses both JSON booleans
// and strings with special defaults for several optional properties.
func mappedField(resourceType, key string, value any) (string, any, bool) {
	switch key {
	case "comment":
		if s, ok := value.(string); ok && !strings.ContainsRune(s, 0) {
			return key, s, true
		}
		return "", nil, false
	case "is_transient":
		return "transient", boolean(value), resourceType != warehouseType
	case "with_managed_access":
		return "managedAccess", boolean(value), resourceType == schemaType
	case "replace_invalid_characters":
		return "replaceInvalidCharacters", boolean(value), resourceType != warehouseType
	case "data_retention_time_in_days", "max_data_extension_time_in_days", "default_ddl_collation",
		"log_level", "metric_level", "trace_level", "storage_serialization_policy":
		if resourceType == warehouseType {
			return "", nil, false
		}
	case "catalog", "external_volume":
		if resourceType != databaseType {
			return "", nil, false
		}
	case "auto_resume", "enable_query_acceleration", "initially_suspended":
		return lowerCamel(key), boolean(value), resourceType == warehouseType
	case "auto_suspend", "query_acceleration_max_scale_factor":
		if resourceType != warehouseType {
			return "", nil, false
		}
		if value == int64(-1) {
			return "", nil, true
		}
	case "min_cluster_count", "max_cluster_count", "max_concurrency_level", "statement_queued_timeout_in_seconds",
		"statement_timeout_in_seconds", "warehouse_type", "warehouse_size", "scaling_policy", "resource_monitor", "generation", "resource_constraint":
		if resourceType != warehouseType {
			return "", nil, false
		}
		if key == "warehouse_size" {
			if s, ok := value.(string); ok {
				value = strings.ToUpper(s)
				switch value {
				case "X-SMALL":
					value = "XSMALL"
				case "X-LARGE":
					value = "XLARGE"
				}
			}
		}
	case "replication":
		blocks, ok := value.([]any)
		return "", nil, resourceType == databaseType && ok && len(blocks) == 0
	case "drop_public_schema_on_creation":
		return "", nil, resourceType == databaseType && value == false
	default:
		return "", nil, false
	}
	if value == "" {
		return "", nil, true
	}
	return lowerCamel(key), value, true
}

func lowerCamel(key string) string {
	parts := strings.Split(key, "_")
	for i := 1; i < len(parts); i++ {
		part := parts[i]
		if part == "ddl" {
			parts[i] = "DDL"
		} else {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, "")
}

func boolean(value any) any {
	switch value {
	case "true":
		return true
	case "false":
		return false
	case "default":
		return nil
	default:
		return value // Invalid types are rejected by the typed decoder.
	}
}

func grants(attrs map[string]any, opts options) ([]target, string) {
	const invalid = "invalidGrant"
	for _, key := range slices.Sorted(maps.Keys(attrs)) {
		value := attrs[key]
		if value == nil || computed(key) {
			continue
		}
		switch key {
		case "account_role_name", "privileges", "on_account_object", "with_grant_option":
		case "always_apply_trigger":
			if value != "" {
				return nil, invalid
			}
		case "always_apply", "all_privileges", "on_account", "strict_privilege_management":
			if value != false {
				return nil, invalid
			}
		case "on_schema", "on_schema_object":
			if blocks, ok := value.([]any); !ok || len(blocks) != 0 {
				return nil, invalid
			}
		default:
			return nil, "unsupportedAttribute"
		}
	}
	role, ok := identifier(attrs["account_role_name"])
	if !ok {
		return nil, invalid
	}
	blocks, ok := attrs["on_account_object"].([]any)
	if !ok || len(blocks) != 1 {
		return nil, invalid
	}
	block, ok := blocks[0].(map[string]any)
	if !ok || len(block) != 2 || block["object_type"] != "DATABASE" {
		return nil, invalid
	}
	db, ok := identifier(block["object_name"])
	if !ok {
		return nil, invalid
	}
	privileges, ok := attrs["privileges"].([]any)
	if !ok || len(privileges) == 0 {
		return nil, invalid
	}
	targets := make([]target, 0, len(privileges))
	for _, raw := range privileges {
		privilege, ok := raw.(string)
		if !ok {
			return nil, invalid
		}
		switch privilege {
		case "USAGE", "MONITOR", "CREATE SCHEMA", "MODIFY":
		default:
			return nil, invalid
		}
		fields := map[string]any{"accountRole": role, "privilege": privilege,
			"on": api.GrantOn{AccountObject: &api.GrantOnAccountObject{ObjectType: "DATABASE", ObjectName: db}}}
		if flag := attrs["with_grant_option"]; flag != nil {
			fields["withGrantOption"] = flag
		}
		obj, reason := typedTarget("GrantPrivilegesToAccountRole", []string{db, role, privilege}, db, fields, &api.GrantPrivilegesToAccountRoleSpec{}, opts)
		if reason != "" {
			return nil, reason
		}
		targets = append(targets, obj)
	}
	slices.SortFunc(targets, func(a, b target) int { return strings.Compare(a.Name, b.Name) })
	return targets, ""
}

// Validate the exact output fields against the API type and its reconciler
// checks. Preserve explicit false on non-pointer fields with omitempty.
func typedTarget(kind string, identity []string, parent string, fields map[string]any, spec interface{ Validate() error }, opts options) (target, string) {
	name := objectName(identity)
	if name == "" || len(name) > 253 {
		return target{}, "invalidName"
	}
	observe := true
	fields["providerRef"] = api.ProviderReference{Name: opts.provider}
	fields["deletionPolicy"] = api.DeletionPolicyOrphan
	fields["managementPolicies"] = api.ManagementPolicies{ObserveOnly: &observe}
	raw, err := json.Marshal(fields)
	if err != nil {
		return target{}, "invalidSpec"
	}
	if strict, err := kjson.UnmarshalStrict(raw, spec); err != nil || len(strict) > 0 || spec.Validate() != nil {
		return target{}, "invalidSpec"
	}
	doc := map[string]any{"apiVersion": api.GroupVersion.String(), "kind": kind,
		"metadata": map[string]string{"name": name, "namespace": opts.namespace}, "spec": fields}
	return target{Kind: kind, Identity: identity, Name: name, Namespace: opts.namespace, parent: parent, document: doc}, ""
}

// A YAML round trip catches implicit booleans in mapping keys (notably "on")
// and any other change to the typed JSON before publication.
func (inv inventory) encode() ([]byte, []byte, error) {
	var docs bytes.Buffer
	for _, row := range inv.Entries {
		for _, obj := range row.Targets {
			raw, err := json.Marshal(obj.document)
			if err != nil {
				return nil, nil, err
			}
			doc, err := yaml.JSONToYAML(raw)
			if err != nil {
				return nil, nil, err
			}
			roundTrip, err := yaml.YAMLToJSONStrict(doc)
			if err != nil {
				return nil, nil, err
			}
			var decoded map[string]any
			if err := kjson.UnmarshalCaseSensitivePreserveInts(roundTrip, &decoded); err != nil {
				return nil, nil, err
			}
			var expected map[string]any
			if err := kjson.UnmarshalCaseSensitivePreserveInts(raw, &expected); err != nil || !reflect.DeepEqual(expected, decoded) {
				return nil, nil, errors.New("manifest round trip failed")
			}
			if docs.Len() > 0 {
				docs.WriteString("---\n")
			}
			docs.Write(doc)
		}
	}
	report, err := json.MarshalIndent(inv, "", "  ")
	return append(report, '\n'), docs.Bytes(), err
}
