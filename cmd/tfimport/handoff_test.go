package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func snapshot(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".tfstate.json"))
	require.NoError(t, err)
	return data
}

func workspace(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

func invoke(t *testing.T, data []byte, want int) (summary, string) {
	t.Helper()
	dir := workspace(t)
	state := filepath.Join(dir, "secret-path")
	out := filepath.Join(dir, "out")
	require.NoError(t, os.WriteFile(state, data, 0600))
	var buf bytes.Buffer
	code := run([]string{"-state", state, "-out", out, "-provider", "default", "-namespace", "sandbox"}, &buf)
	require.Equal(t, want, code, buf.String())
	require.NotContains(t, buf.String(), "secret-")
	var result summary
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	require.Equal(t, 1, result.Version)
	require.Equal(t, result.Instances, result.Blocked+result.ExcludedData+result.Converted)
	current, err := os.ReadFile(state)
	require.NoError(t, err)
	require.Equal(t, data, current)
	if code != 0 {
		require.NoDirExists(t, out)
	}
	return result, out
}

func TestBlockedInventory(t *testing.T) {
	got, _ := invoke(t, snapshot(t, "blocked"), 2)
	assert.Equal(t, 4, got.Instances)
	assert.Equal(t, 4, got.Blocked)
	assert.Equal(t, map[string]int{"nameCollision": 2, "invalidGrant": 1, "unsupportedResource": 1}, got.Reasons)
}

func TestReviewBundle(t *testing.T) {
	data := snapshot(t, "handoff")
	got, dir := invoke(t, data, 0)
	assert.Equal(t, 5, got.Instances)
	assert.Equal(t, 4, got.Converted)
	assert.Equal(t, 1, got.ExcludedData)
	assert.Equal(t, 5, got.Objects)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 2)
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	require.NoError(t, err)
	var report inventory
	require.NoError(t, json.Unmarshal(raw, &report))
	require.Len(t, report.Entries, 5)
	assert.Contains(t, report.Entries[0].Address, ".data.snowflake_databases.")
	assert.Contains(t, report.Entries[1].Address, `module.data[0].snowflake_database.team["team\"quoted"]`)
	assert.Len(t, report.Entries[2].Targets, 2)
	assert.Contains(t, report.Entries[3].Address, "reporting[0]")
	assert.NotContains(t, string(raw), "not-exported")
	assert.NotContains(t, string(raw), "multiline")
	_, again := invoke(t, data, 0)
	for _, file := range files {
		first, err := os.ReadFile(filepath.Join(dir, file.Name()))
		require.NoError(t, err)
		second, err := os.ReadFile(filepath.Join(again, file.Name()))
		require.NoError(t, err)
		assert.Equal(t, first, second)
	}
}

func TestInvalidInput(t *testing.T) {
	for name, data := range map[string]string{
		"show":      `{"format_version":"1.0","values":{"root_module":{}}}`,
		"version":   `{"version":3,"resources":[]}`,
		"duplicate": `{"version":3,"version":4,"resources":[]}`,
		"dataOnly":  `{"version":4,"resources":[{"mode":"data","type":"warehouse","name":"read","instances":[{}]}]}`,
		"empty":     `{"version":4,"resources":[]}`,
		"invalid":   `{"version":"secret-value"`,
	} {
		t.Run(name, func(t *testing.T) { invoke(t, []byte(data), 2) })
	}
}

func TestAmbiguousInstances(t *testing.T) {
	for name, change := range map[string]func(map[string]any, map[string]any, map[string]any){
		"missingParent":    func(_, _, a map[string]any) { a["database"] = "OTHER" },
		"deposed":          func(_, i, _ map[string]any) { i["deposed"] = "d0000001" },
		"tainted":          func(_, i, _ map[string]any) { i["status"] = "tainted" },
		"badMode":          func(r, _, _ map[string]any) { r["mode"] = "ephemeral" },
		"missingFields":    func(_, i, _ map[string]any) { i["attributes"] = nil },
		"unsupportedField": func(_, _, a map[string]any) { a["secret-attribute"] = "secret-query" },
		"malformed": func(_, i, a map[string]any) {
			i["index_key"] = "secret-index"
			a["data_retention_time_in_days"] = "secret-value"
		},
		"fraction":         func(_, _, a map[string]any) { a["data_retention_time_in_days"] = 1.5 },
		"tooLong":          func(_, _, a map[string]any) { a["name"] = strings.Repeat("x", 256) },
		"scope":            func(r, _, _ map[string]any) { r["provider"] = r["provider"].(string) + "_other" },
		"duplicateAddress": func(r, i, _ map[string]any) { r["instances"] = []any{i, i} },
	} {
		t.Run(name, func(t *testing.T) {
			var s map[string]any
			require.NoError(t, json.Unmarshal(snapshot(t, "handoff"), &s))
			r := s["resources"].([]any)[0].(map[string]any)
			i := r["instances"].([]any)[0].(map[string]any)
			change(r, i, i["attributes"].(map[string]any))
			data, err := json.Marshal(s)
			require.NoError(t, err)
			got, _ := invoke(t, data, 2)
			assert.Positive(t, got.Blocked)
		})
	}
}

type rejectTransport struct{ calls int }

func (r *rejectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls++
	return nil, errors.New("network forbidden")
}

func TestOfflineReview(t *testing.T) {
	dir := workspace(t)
	marker := filepath.Join(dir, "invoked")
	t.Setenv("PATH", dir)
	t.Setenv("TRAP", marker)
	for _, cmd := range []string{"terraform", "tofu", "kubectl", "snow"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, cmd), []byte("#!/bin/sh\n: > \"$TRAP\"\nexit 1\n"), 0700))
	}
	old := http.DefaultTransport
	probe := new(rejectTransport)
	http.DefaultTransport = probe
	t.Cleanup(func() { http.DefaultTransport = old })
	data := snapshot(t, "handoff")
	_, out := invoke(t, data, 0)
	before, err := os.ReadFile(filepath.Join(out, "report.json"))
	require.NoError(t, err)
	changed := bytes.Replace(data, []byte(`"serial": 42`), []byte(`"serial": 43`), 1)
	_, next := invoke(t, changed, 0)
	after, err := os.ReadFile(filepath.Join(next, "report.json"))
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
	assert.Contains(t, string(before), `"serial": 42`)
	assert.Contains(t, string(after), `"serial": 43`)
	for _, args := range [][]string{{"-remove-script", "secret-path"}, {"-remove-script=secret-path"}, {"-apply"}, {"-provider", "secret-query"}} {
		var buf bytes.Buffer
		assert.Equal(t, 1, run(args, &buf))
		assert.NotContains(t, buf.String(), "secret-")
	}
	assert.Zero(t, probe.calls)
	assert.NoFileExists(t, marker)
}

func TestGrantAndScopeRejections(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"duplicatePrivilege": func(a map[string]any) { a["privileges"] = []any{"USAGE", "USAGE"} },
		"ownership":          func(a map[string]any) { a["privileges"] = []any{"OWNERSHIP"} },
		"implicit":           func(a map[string]any) { a["all_privileges"] = true },
		"mixedTargets":       func(a map[string]any) { a["on_account"] = true },
		"ambiguous":          func(a map[string]any) { a["on_account_object"] = []any{map[string]any{}, map[string]any{}} },
		"partial":            func(a map[string]any) { a["privileges"] = []any{"USAGE", false} },
		"missingParent": func(a map[string]any) {
			a["on_account_object"] = []any{map[string]any{"object_type": "DATABASE", "object_name": "team db"}}
		},
		"alwaysApply": func(a map[string]any) { a["always_apply"] = true },
		"unknownTarget": func(a map[string]any) {
			a["on_account_object"] = []any{map[string]any{"object_type": "DATABASE", "object_name": "Team DB", "other": true}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var s map[string]any
			require.NoError(t, json.Unmarshal(snapshot(t, "handoff"), &s))
			r := s["resources"].([]any)[2].(map[string]any)
			change(r["instances"].([]any)[0].(map[string]any)["attributes"].(map[string]any))
			raw, err := json.Marshal(s)
			require.NoError(t, err)
			got, _ := invoke(t, raw, 2)
			assert.Equal(t, 1, got.Blocked)
			assert.Equal(t, 3, got.Objects)
		})
	}
}

func TestInventoryOrderDoesNotChangeBundle(t *testing.T) {
	var s map[string]any
	original := snapshot(t, "handoff")
	require.NoError(t, json.Unmarshal(original, &s))
	resources := s["resources"].([]any)
	grants := resources[2].(map[string]any)["instances"].([]any)[0].(map[string]any)["attributes"].(map[string]any)
	slices.Reverse(grants["privileges"].([]any))
	slices.Reverse(resources)
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	_, a := invoke(t, original, 0)
	_, b := invoke(t, raw, 0)
	for _, name := range []string{"report.json", "manifests.yaml"} {
		left, err := os.ReadFile(filepath.Join(a, name))
		require.NoError(t, err)
		right, err := os.ReadFile(filepath.Join(b, name))
		require.NoError(t, err)
		assert.Equal(t, left, right)
	}
}

func TestLiteralInstanceAddress(t *testing.T) {
	res := resource{Type: "snowflake_database", Name: "db", Mode: "managed", Module: `module.team["west"].module.scope[0]`}
	for raw, want := range map[string]string{
		`${chosen}%{if true}`: `"$${chosen}%%{if true}"`,
		"\x00\a\b\u007f":      `"\u0000\u0007\u0008\u007f"`,
		"📈\n\t\"\\":           `"📈\n\t\"\\"`,
	} {
		got, ok := address(res, instance{Index: raw})
		require.True(t, ok)
		assert.Equal(t, res.Module+".snowflake_database.db["+want+"]", got)
	}
	for _, bad := range []string{`module.team["${expr}"]`, `module.team["\x01"]`, `module.team["bad\q"]`, `module.team[01]`} {
		res.Module = bad
		_, ok := address(res, instance{})
		assert.False(t, ok, bad)
	}
}

func TestCheckOnly(t *testing.T) {
	for _, test := range []struct {
		fixture string
		code    int
		outcome string
	}{{"handoff", 0, "checked"}, {"blocked", 2, "blocked"}} {
		dir := workspace(t)
		snap := filepath.Join(dir, "input")
		require.NoError(t, os.WriteFile(snap, snapshot(t, test.fixture), 0600))
		args := []string{"-state", snap, "-namespace", "sandbox", "-provider", "default", "-check"}
		var out bytes.Buffer
		require.Equal(t, test.code, run(args, &out))
		var s summary
		require.NoError(t, json.Unmarshal(out.Bytes(), &s))
		require.Equal(t, test.outcome, s.Outcome)
		require.NotContains(t, out.String(), "module.")
		out.Reset()
		require.Equal(t, 1, run(slices.Concat(args, []string{"-out", filepath.Join(dir, "review")}), &out))
		files, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, files, 1)
	}
}
