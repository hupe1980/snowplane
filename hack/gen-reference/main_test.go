package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchemaTextStaysInOneTableCell(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	fields(&b, schema{
		Properties: map[string]schema{
			"z": {Type: "boolean", Default: false},
			"items": {Type: "array", Items: &schema{Type: "object", Required: []string{"name"}, Properties: map[string]schema{
				"name": {Type: "string", Description: "Two lines\nwith | and <em>markup</em>"},
			}}},
		},
	}, "spec")
	result := b.String()
	require.Equal(t, 3, strings.Count(result, "\n"))
	require.Contains(t, result, "`spec.items[].name` | string | **Required.** Two lines with &#124; and &lt;em&gt;markup&lt;/em&gt;")
	require.Contains(t, result, "Default `false`.")
	require.True(t, strings.HasPrefix(result, "| `spec.items`"))
}

func TestLandingExamplesMatchPublishedSamples(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"database", "schema", "warehouse"} {
		src, err := os.ReadFile(filepath.Join("../../config/samples", kind+"_basic.yaml"))
		require.NoError(t, err)
		rendered, err := os.ReadFile(filepath.Join("../../site/static/examples", kind+".yaml"))
		require.NoError(t, err)
		var lines []string
		for line := range strings.Lines(string(src)) {
			if !strings.HasPrefix(line, "#") {
				lines = append(lines, line)
			}
		}
		require.Equal(t, strings.Join(lines, ""), string(rendered), kind)
	}
}
