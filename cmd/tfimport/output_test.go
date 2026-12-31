//go:build darwin || linux

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestPrivateTypedManifests(t *testing.T) {
	_, dir := invoke(t, snapshot(t, "handoff"), 0)
	for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "manifests.yaml"): 0600, filepath.Join(dir, "report.json"): 0600} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifests.yaml"))
	require.NoError(t, err)
	decode := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(raw), 4096)
	count := 0
	for {
		var obj map[string]any
		err := decode.Decode(&obj)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		count++
		spec := obj["spec"].(map[string]any)
		assert.Equal(t, "Orphan", spec["deletionPolicy"])
		assert.Equal(t, true, spec["managementPolicies"].(map[string]any)["observeOnly"])
		assert.NotContains(t, obj, "status")
		switch obj["kind"] {
		case "GrantPrivilegesToAccountRole":
			assert.Contains(t, spec, "on")
			assert.NotContains(t, spec, "true")
			assert.Equal(t, false, spec["withGrantOption"])
		case "Database":
			assert.Equal(t, "Team DB", spec["name"])
			assert.Equal(t, false, spec["transient"])
			assert.EqualValues(t, 0, spec["dataRetentionTimeInDays"])
			assert.Contains(t, spec["comment"], "multiline\ncomment")
		case "Warehouse":
			assert.EqualValues(t, 0, spec["autoSuspend"])
			assert.Equal(t, false, spec["autoResume"])
			assert.Equal(t, "XSMALL", spec["warehouseSize"])
		case "Schema":
			assert.Equal(t, false, spec["managedAccess"])
			assert.Equal(t, "team-db", spec["databaseRef"].(map[string]any)["name"])
		default:
			t.Fatalf("unexpected object kind %v", obj["kind"])
		}
	}
	assert.Equal(t, 5, count)
}

func TestRefuseExistingDestinations(t *testing.T) {
	dir := workspace(t)
	data := snapshot(t, "handoff")
	state := filepath.Join(dir, "state")
	require.NoError(t, os.WriteFile(state, data, 0600))
	require.NoError(t, os.Link(state, filepath.Join(dir, "hard")))
	require.NoError(t, os.Symlink(state, filepath.Join(dir, "soft")))
	require.NoError(t, os.Symlink(dir, filepath.Join(dir, "alias")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "occupied"), 0700))
	for _, name := range []string{"state", "soft", "hard", "occupied", "alias/new", "absent-parent/new"} {
		var buf bytes.Buffer
		assert.Equal(t, 1, run([]string{"-state", state, "-out", filepath.Join(dir, name), "-provider", "default", "-namespace", "sandbox"}, &buf), name)
	}
	after, err := os.ReadFile(state)
	require.NoError(t, err)
	assert.Equal(t, data, after)
	assert.NoDirExists(t, filepath.Join(dir, "new"))
	entries, err := os.ReadDir(filepath.Join(dir, "occupied"))
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestPublicationFailure(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		dir := workspace(t)
		writes := 0
		err := publish(filepath.Join(dir, "bundle"), []byte("report"), []byte("manifest"), func(fd int, name string, data []byte) error {
			if err := stageFile(fd, name, data); err != nil {
				return err
			}
			writes++
			if writes == failAt {
				return io.ErrShortWrite
			}
			return nil
		})
		require.ErrorIs(t, err, io.ErrShortWrite)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, entries)
	}
}

func TestExclusivePublication(t *testing.T) {
	dir := workspace(t)
	out := filepath.Join(dir, "bundle")
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := range cap(results) {
		wg.Go(func() { results <- publish(out, []byte{byte(i)}, []byte{byte(i)}, stageFile) })
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		}
	}
	require.Equal(t, 1, success)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	report, err := os.ReadFile(filepath.Join(out, "report.json"))
	require.NoError(t, err)
	docs, err := os.ReadFile(filepath.Join(out, "manifests.yaml"))
	require.NoError(t, err)
	assert.Equal(t, docs, report)
}
