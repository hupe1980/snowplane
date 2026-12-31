package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func putFile(t *testing.T, root, path, contents string) {
	t.Helper()
	p := filepath.Join(root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte(contents), 0o600))
}

func TestIndependentSchemaComparison(t *testing.T) {
	expected, actual := t.TempDir(), t.TempDir()
	for _, name := range []string{"database.yaml", "schema.yaml"} {
		putFile(t, expected, sourceCRDs+"/"+name, "default: Retain")
		for _, tree := range []string{sourceCRDs, chartCRDs} {
			putFile(t, actual, tree+"/"+name, "default: Retain")
		}
	}
	for _, name := range []string{"zz_generated.deepcopy.go", "zz_generated_accessors.go", "zz_generated_fieldexport_kinds.go"} {
		putFile(t, expected, apiPath+"/"+name, "expected")
		putFile(t, actual, apiPath+"/"+name, "expected")
	}
	require.NoError(t, compareSchemas(expected, actual))
	for _, tree := range []string{sourceCRDs, chartCRDs} {
		putFile(t, actual, tree+"/database.yaml", "default: Delete")
	}
	require.NoError(t, os.Remove(filepath.Join(actual, sourceCRDs, "schema.yaml")))
	putFile(t, actual, chartCRDs+"/orphan.yaml", "extra")
	putFile(t, actual, apiPath+"/zz_generated_accessors.go", "obsolete")
	putFile(t, actual, apiPath+"/zz_generated_fieldexport_kinds.go", "obsolete")
	err := compareSchemas(expected, actual)
	for _, path := range []string{sourceCRDs + "/database.yaml", chartCRDs + "/database.yaml", sourceCRDs + "/schema.yaml", chartCRDs + "/orphan.yaml", apiPath + "/zz_generated_accessors.go", apiPath + "/zz_generated_fieldexport_kinds.go"} {
		require.ErrorContains(t, err, path)
	}
}

func TestGeneratedRegistryMustMatchUniqueCRDKinds(t *testing.T) {
	root := t.TempDir()
	for _, kind := range []string{"Database", "FieldExport", "ProviderConfig"} {
		putFile(t, root, sourceCRDs+"/"+kind+".yaml", "spec:\n  names:\n    kind: "+kind+"\n")
	}
	registry := apiPath + "/zz_generated_fieldexport_kinds.go"
	putFile(t, root, registry, "\"Database\",\n")
	got, err := schemaKinds(root)
	require.NoError(t, err)
	require.Equal(t, []string{"Database", "FieldExport", "ProviderConfig"}, got)
	for _, stale := range []string{"", "\"Warehouse\",\n", "\"Database\",\n\"Database\",\n"} {
		putFile(t, root, registry, stale)
		_, err := schemaKinds(root)
		require.ErrorContains(t, err, "FieldExport kind registry")
	}
}
