package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestReleaseCLI(t *testing.T) {
	f := newFixture()
	now := func() time.Time { return time.Unix(f.clock, 0) }
	planFile := t.TempDir() + "/plan.json"
	approvalFile := t.TempDir() + "/approval.json"
	require.NoError(t, os.WriteFile(planFile, []byte(encode(f.p)), 0600))
	require.NoError(t, os.WriteFile(approvalFile, []byte(encode(f.a)), 0600))
	args := []string{"-plan", planFile, "-approval", approvalFile}
	out, err := command(args[:2], now)
	require.NoError(t, err)
	require.Equal(t, f.p.Request.journalName(), out)
	out, err = command(args, now)
	require.NoError(t, err)
	require.Equal(t, "ApprovalMatched", out)
	for _, extra := range [][]string{{"-apply"}, {"-key-file", "private-canary"}, {"-private-canary"}, {"private-canary"}} {
		out, err = command(append(args, extra...), now)
		require.Error(t, err)
		require.Empty(t, out)
		require.NotContains(t, err.Error(), "private-canary")
	}
	for _, raw := range []string{"null", encode(f.p) + "{}", strings.Replace(encode(f.p), `"request":`, `"request":null,"request":`, 1), strings.Replace(encode(f.p), `"request":`, `"Request":`, 1), strings.Replace(encode(f.p), `"request":{`, `"request":{"extra":"private-canary",`, 1), strings.Repeat(" ", maxInput) + encode(f.p)} {
		require.NoError(t, os.WriteFile(planFile, []byte(raw), 0600))
		out, err = command(args, now)
		require.Error(t, err)
		require.Empty(t, out)
		require.NotContains(t, err.Error(), "private-canary")
	}
}

// The published approval deliberately expired before distribution.
func TestReleaseExamples(t *testing.T) {
	args := []string{"-plan", "../../hack/dbt-release-plan.example.json", "-approval", "../../hack/dbt-release-approval.example.json"}
	now := func() time.Time { return time.Unix(1700000060, 0) }
	out, err := command(args[:2], now)
	require.NoError(t, err)
	require.Regexp(t, "^snowplane-dbt-[a-f0-9]{24}$", out)
	out, err = command(args, now)
	require.NoError(t, err)
	require.Equal(t, "ApprovalMatched", out)
	_, err = command(args, func() time.Time { return time.Unix(1700000900, 0) })
	require.ErrorIs(t, err, errApproval)
}
