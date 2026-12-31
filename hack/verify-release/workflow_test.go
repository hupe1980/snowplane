package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestReleaseWorkflowTrustBoundaries(t *testing.T) {
	src, err := os.ReadFile("../../.github/workflows/release.yml")
	require.NoError(t, err)
	var workflow struct {
		Permissions map[string]string
		Jobs        map[string]struct {
			Permissions map[string]string
			Environment string
			If          string
			Needs       []string
			Steps       []struct {
				Uses, Run string
				Env       map[string]string
			}
		}
	}
	require.NoError(t, yaml.Unmarshal(src, &workflow))
	require.Equal(t, map[string]string{"contents": "read"}, workflow.Permissions)
	pinned := regexp.MustCompile(`@[a-f0-9]{40}$`)
	for name, job := range workflow.Jobs {
		for _, step := range job.Steps {
			for _, value := range step.Env {
				if strings.Contains(value, "secrets.") {
					require.Equal(t, "sandbox", name)
					require.Contains(t, step.Run, "TestWarehouse_FullLifecycle")
				}
			}
			if step.Uses != "" {
				require.Regexp(t, pinned, step.Uses, name)
			}
		}
		if name == "check" {
			require.Empty(t, job.Permissions)
			require.Empty(t, job.Environment)
			continue
		}
		require.Contains(t, job.If, "needs.check.outputs.valid == 'true'", name)
		require.Contains(t, job.If, "github.ref_protected", name)
		require.NotEmpty(t, job.Environment, name)
		require.Contains(t, job.Needs, "check", name)
	}
	require.Contains(t, workflow.Jobs, "check")
	sandbox := workflow.Jobs["sandbox"]
	require.Equal(t, "snowflake-sandbox", sandbox.Environment)
	require.Contains(t, sandbox.If, "github.event_name == 'workflow_dispatch'")
	require.Contains(t, sandbox.If, "inputs.sandbox")
	require.Equal(t, map[string]string{"contents": "read"}, sandbox.Permissions)
	for _, name := range []string{"candidate", "publish"} {
		require.Contains(t, workflow.Jobs[name].If, "github.event_name == 'push'")
	}
	require.NotContains(t, workflow.Jobs["publish"].Permissions, "id-token")
	require.Equal(t, "read", workflow.Jobs["candidate"].Permissions["contents"])
	require.NotContains(t, workflow.Jobs["candidate"].Permissions, "packages")
	ci, err := os.ReadFile("../../.github/workflows/ci.yml")
	require.NoError(t, err)
	require.NotContains(t, string(ci), "secrets.")
	require.NotContains(t, string(ci), "pull_request_target")
	require.NotContains(t, string(ci), ": write")
	require.Contains(t, workflow.Jobs, "publish")
	require.Contains(t, workflow.Jobs["publish"].Needs, "candidate")
	require.NotContains(t, string(src), "pull_request_target")
	require.NotContains(t, string(src), "windows/")
	publish, err := os.ReadFile("publish.sh")
	require.NoError(t, err)
	require.Contains(t, string(publish), "gh attestation verify")
	require.Contains(t, string(publish), "verify-release verify")
	require.Less(t, strings.Index(string(publish), "verify-release verify"), strings.Index(string(publish), "gh release edit"))
}
