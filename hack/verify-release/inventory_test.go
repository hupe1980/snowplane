package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const sampleRevision = "1234567890123456789012345678901234567890"

func TestCanonicalReleaseIdentity(t *testing.T) {
	for _, tag := range []string{"v1.2.3", "v1.2.3-rc.2"} {
		require.NoError(t, (identity{tag, sampleRevision}).validate())
	}
	for _, tag := range []string{"1.0.0", "v1.0", "v01.2.3", "v1.0.0+build", "v1.2.3;exit", "v1.2.3-01", "v1.0.0\n"} {
		require.Error(t, (identity{tag, sampleRevision}).validate(), tag)
	}
	require.Error(t, (identity{"v1.2.3", "main"}).validate())
}

func TestCandidateRejectsSubstitutionAndRetry(t *testing.T) {
	t.Chdir("../..")
	id := identity{"v1.0.0-rc.1", sampleRevision}
	dir := t.TempDir()
	index, archive := fixtureImage(t, id)
	digest := hashBytes([]byte(index))
	putFile(t, dir, indexName, index)
	putFile(t, dir, archiveName, archive)
	for _, arch := range platforms {
		putFile(t, dir, versionFile(arch), id.managerVersion()+"\n")
	}
	for _, name := range binaries {
		putFile(t, dir, name, "tfimport fixture")
	}
	require.NoError(t, stage(id, dir, digest))
	require.NoError(t, verify(id, dir, digest))
	require.Error(t, stage(id, dir, digest), "retry must not overwrite staged files")
	require.Error(t, verify(id, dir, "latest"))
	require.Error(t, verify(id, dir, "sha256:"+strings.Repeat("a", 64)))
	require.Error(t, verify(identity{"v1.0.0", sampleRevision}, dir, digest))
	for _, file := range []string{archiveName, indexName, versionFile("amd64"), chartName(id), supportName, bundleName, checksumsName, inventoryName, binaries[0]} {
		name := filepath.Join(dir, file)
		data, err := os.ReadFile(name)
		require.NoError(t, err)
		putFile(t, dir, file, "unexpected substitute")
		require.Error(t, verify(id, dir, digest), file)
		require.NoError(t, os.WriteFile(name, data, 0o600))
	}
	putFile(t, dir, "unexpected.bin", "extra")
	require.Error(t, verify(id, dir, digest))
	require.NoError(t, os.Remove(filepath.Join(dir, binaries[0])))
	require.Error(t, verify(id, dir, digest))
}

func fixtureIndex() string {
	return fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"digest":"sha256:%s","platform":{"os":"linux","architecture":"amd64"}},{"digest":"sha256:%s","platform":{"os":"linux","architecture":"arm64"}}]}`, strings.Repeat("a", 64), strings.Repeat("b", 64))
}

func TestRejectInvalidPlatformIndex(t *testing.T) {
	for _, bad := range []string{"{}", strings.ReplaceAll(fixtureIndex(), "linux", "darwin"), strings.ReplaceAll(fixtureIndex(), "amd64", "arm64"), strings.ReplaceAll(fixtureIndex(), "sha256:", "md5:")} {
		_, err := platformDigests([]byte(bad))
		require.Error(t, err)
	}
}

func TestSupportCannotInferLiveOperationsFromConnectivity(t *testing.T) {
	id := identity{"v1.0.0-rc.1", sampleRevision}
	table := support(id, []string{"Database", "Schema", "SharedDatabase", "SecondaryDatabase", "Warehouse", "DBTProject", "Streamlit"})
	require.False(t, table.PilotReady)
	for _, kind := range []string{"Database", "Schema", "SharedDatabase", "SecondaryDatabase"} {
		require.Equal(t, unsupported, table.Kinds[kind].Live["drop"])
	}
	require.Equal(t, unsupported, table.Kinds["DBTProject"].Live["create"])
	require.Equal(t, unsupported, table.Kinds["Streamlit"].Live["automaticActivation"])
	for _, row := range table.Kinds {
		for _, cell := range row.Live {
			require.Contains(t, []string{unsupported, unverified}, cell)
		}
	}
}

// Build an in-memory OCI fixture with synthetic layers. The package checks
// consume real chart bytes while actual image execution stays in protected CI.
func fixtureImage(t *testing.T, id identity) (string, string) {
	t.Helper()
	return buildFixtureImage(t, id, false)
}

func buildFixtureImage(t *testing.T, id identity, wrapper bool) (string, string) {
	t.Helper()
	var data bytes.Buffer
	tw := tar.NewWriter(&data)
	add := func(name, body string) string {
		digest := hashBytes([]byte(body))
		if name == "" {
			name = "blobs/sha256/" + strings.TrimPrefix(digest, "sha256:")
		}
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
		return digest
	}
	layer := add("", "fixture-layer")
	descriptors := make([]string, 0, len(platforms))
	for _, arch := range platforms {
		config := add("", fmt.Sprintf(`{"os":"linux","architecture":"%s","config":{"Labels":{"org.opencontainers.image.version":"%s","org.opencontainers.image.revision":"%s"}}}`, arch, id.Tag, id.Revision))
		manifest := add("", fmt.Sprintf(`{"config":{"digest":"%s"},"layers":[{"digest":"%s"}]}`, config, layer))
		descriptors = append(descriptors, fmt.Sprintf(`{"digest":"%s","platform":{"os":"linux","architecture":"%s"}}`, manifest, arch))
	}
	index := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[%s]}`, strings.Join(descriptors, ","))
	if wrapper {
		digest := add("", index)
		add("index.json", fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":"%s"}]}`, digest))
	} else {
		add("index.json", index)
	}
	require.NoError(t, tw.Close())
	return index, data.String()
}

func TestOCIRejectsChangedLayerAndWrongBuildIdentity(t *testing.T) {
	id := identity{"v1.0.0", sampleRevision}
	index, archive := fixtureImage(t, id)
	digest := hashBytes([]byte(index))
	digests, err := platformDigests([]byte(index))
	require.NoError(t, err)
	dir := t.TempDir()
	path := filepath.Join(dir, archiveName)
	putFile(t, dir, archiveName, archive)
	require.NoError(t, verifyOCI(path, id, digest, digests))
	require.Error(t, verifyOCI(path, identity{"v1.2.0", sampleRevision}, digest, digests))
	_, wrappedArchive := buildFixtureImage(t, id, true)
	putFile(t, dir, archiveName, wrappedArchive)
	require.NoError(t, verifyOCI(path, id, digest, digests))
	putFile(t, dir, archiveName, strings.Replace(archive, "fixture-layer", "changed-layer", 1))
	require.ErrorContains(t, verifyOCI(path, id, digest, digests), "corrupt OCI blob")
}

// A prerelease cannot be upgraded by attaching an unchecked live report.
// Tests deliberately keep the rest of the table byte-identical.
func TestSupportRejectsInflatedEvidence(t *testing.T) {
	id := identity{"v1.0.0-rc.1", sampleRevision}
	kinds := []string{"Database", "Schema", "Warehouse"}
	dir := t.TempDir()
	require.NoError(t, checkSupport(id, dir, kinds, true))
	require.NoError(t, checkSupport(id, dir, kinds, false))
	for name, edit := range map[string]func(*supportTable){
		"missing schema evidence":  func(s *supportTable) { s.SchemaEvidence = "" },
		"missing kind":             func(s *supportTable) { delete(s.Kinds, "Database") },
		"stale revision":           func(s *supportTable) { s.Revision = strings.Repeat("a", 40) },
		"unsupported drop":         func(s *supportTable) { s.Kinds["Schema"].Live["drop"] = "verified" },
		"count without layout":     func(s *supportTable) { s.LiveAccountCount = 2 },
		"simulated second account": func(s *supportTable) { s.LiveLayout = "two-account"; s.LiveAccountCount = 1 },
		"login only":               func(s *supportTable) { s.Kinds["Warehouse"].Live["login"] = "verified" },
		"mocked creation":          func(s *supportTable) { s.Kinds["Warehouse"].Live["create"] = "verified" },
		"interrupted cleanup":      func(s *supportTable) { s.Kinds["Warehouse"].Live["drop"] = "pending"; s.PilotReady = true },
		"unreviewed pilot":         func(s *supportTable) { s.PilotReady = true },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := support(id, kinds)
			edit(&candidate)
			fixture, err := json.MarshalIndent(candidate, "", "  ")
			require.NoError(t, err)
			putFile(t, dir, supportName, string(fixture)+"\n")
			require.ErrorContains(t, checkSupport(id, dir, kinds, false), supportName)
		})
	}
}
