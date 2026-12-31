// Command gen-reference renders the served Kubernetes API for the public site.
// Run from the repository root with just site-reference.
package main

import (
	"fmt"
	"html"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const destination = "site/content/reference"

type schema struct {
	Type        string
	Description string
	Default     any
	Enum        []any
	Properties  map[string]schema
	Required    []string
	Items       *schema
	Validations []struct{ Message string } `json:"x-kubernetes-validations"`
}

type definition struct {
	Spec struct {
		Group    string
		Names    struct{ Kind, Plural string }
		Versions []struct {
			Name    string
			Storage bool
			Schema  struct{ OpenAPIV3Schema schema }
		}
	}
}

func text(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("|", "&#124;", "`", "&#96;", "*", "&#42;", "[", "&#91;", "]", "&#93;").Replace(html.EscapeString(s))
}

func fields(out *strings.Builder, obj schema, parent string) {
	for _, name := range slices.Sorted(maps.Keys(obj.Properties)) {
		f := obj.Properties[name]
		path := parent + "." + name
		kind := f.Type
		if f.Items != nil {
			kind = f.Items.Type + "[]"
		}
		var info []string
		if slices.Contains(obj.Required, name) && strings.HasPrefix(parent, "spec") {
			info = append(info, "**Required.**")
		}
		if f.Default != nil {
			info = append(info, fmt.Sprintf("Default `%s`.", text(fmt.Sprint(f.Default))))
		}
		if len(f.Enum) > 0 {
			values := make([]string, len(f.Enum))
			for i, v := range f.Enum {
				values[i] = "`" + text(fmt.Sprint(v)) + "`"
			}
			info = append(info, "Values are "+strings.Join(values, ", ")+".")
		}
		info = append(info, text(f.Description))
		for _, v := range f.Validations {
			if v.Message != "" {
				info = append(info, text(v.Message))
			}
		}
		fmt.Fprintf(out, "| `%s` | %s | %s |\n", path, kind, strings.Join(info, " "))
		if f.Items != nil {
			fields(out, *f.Items, path+"[]")
		} else {
			fields(out, f, path)
		}
	}
}

func generate(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var spec definition
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return "", err
	}
	kind := spec.Spec.Names.Kind
	for _, version := range spec.Spec.Versions {
		if !version.Storage {
			continue
		}
		root := version.Schema.OpenAPIV3Schema
		obj, ok := root.Properties["spec"]
		if !ok || kind == "" || len(obj.Properties) == 0 {
			return "", fmt.Errorf("missing kind or spec in %s", path)
		}
		var out strings.Builder
		description := "Configure " + kind + " with Snowplane. Find example Kubernetes YAML, required fields, defaults, validation rules and status."
		fmt.Fprintf(&out, "+++\ntitle = %q\ndescription = %q\n[extra]\ngroup = \"API reference\"\n+++\n\n", kind, description)
		apiVersion := spec.Spec.Group + "/" + version.Name
		const repo = "https://github.com/hupe1980/snowplane/blob/main/"
		fmt.Fprintf(&out, "`%s` · [Source schema](%s%s)", apiVersion, repo, path)
		sample := strings.ToLower(kind) + "_basic.yaml"
		switch kind {
		case "ExternalTable":
			sample = "external_table_basic.yaml"
		case "FieldExport":
			sample = "fieldexport_configmap.yaml"
		case "ProviderConfig":
			sample = "providerconfig_keypair.yaml"
		case "TableConstraint":
			sample = "tableconstraint_primarykey.yaml"
		}
		if _, err := os.Stat("config/samples/" + sample); err != nil {
			return "", fmt.Errorf("example for %s: %w", kind, err)
		}
		fmt.Fprintf(&out, " · [Example YAML](%sconfig/samples/%s)", repo, sample)
		fmt.Fprintf(&out, "\n\n```sh\nkubectl explain %s.spec --api-version=%s --recursive\n```\n\n", spec.Spec.Names.Plural, apiVersion)
		switch kind {
		case "DBTProject":
			out.WriteString("Use [read-only observation](@/dbt-projects.md) with `observeOnly: true` and `deletionPolicy: Orphan`. The controller never deploys the project.\n\n")
		case "DynamicTable":
			out.WriteString("Before changing the query, [review reinitialization and update policies](@/drift-detection.md#can-i-change-a-dynamic-table-query).\n\n")
		case "Database", "Schema", "SharedDatabase", "SecondaryDatabase":
			out.WriteString("Only `deletionPolicy: Orphan` is allowed. [Removing the resource](@/annotations.md#pause-and-delete) retains the Snowflake object.\n\n")
		}
		for _, key := range []string{"spec", "status"} {
			part, ok := root.Properties[key]
			if !ok {
				continue
			}
			label := "Desired state"
			if key == "status" {
				label = "Observed status"
			}
			fmt.Fprintf(&out, "## %s\n\n", label)
			if _, managed := part.Properties["managementPolicies"]; key == "spec" && managed {
				out.WriteString("Required fields apply when their containing object is present. See [management policies](@/annotations.md) for lifecycle defaults.\n\n")
			}
			out.WriteString("| Field | Type | Behavior |\n| --- | --- | --- |\n")
			fields(&out, part, key)
			if len(part.Validations) > 0 {
				out.WriteString("\n### Validation rules for " + key + "\n\n")
				for _, v := range part.Validations {
					if v.Message != "" {
						fmt.Fprintf(&out, "- %s\n", text(v.Message))
					}
				}
			}
			out.WriteString("\n")
		}
		file := filepath.Join(destination, strings.ToLower(kind)+".md")
		return file, os.WriteFile(file, []byte(out.String()), 0o644)
	}
	return "", fmt.Errorf("missing storage version in %s", path)
}

func main() {
	paths, err := filepath.Glob("config/crd/bases/*.yaml")
	if err != nil || len(paths) == 0 {
		log.Fatal("expected CRDs under config/crd/bases")
	}
	keep := map[string]bool{}
	for _, path := range paths {
		file, err := generate(path)
		if err != nil {
			log.Fatal(err)
		}
		if keep[file] {
			log.Fatal("duplicate reference page: ", file)
		}
		keep[file] = true
	}
	old, err := filepath.Glob(destination + "/*.md")
	if err != nil {
		log.Fatal(err)
	}
	for _, path := range old {
		if !keep[path] && filepath.Base(path) != "_index.md" {
			if err := os.Remove(path); err != nil {
				log.Fatal(err)
			}
		}
	}
	fmt.Printf("Generated %d resource pages\n", len(keep))
}
