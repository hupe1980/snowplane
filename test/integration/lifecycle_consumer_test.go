//go:build integration

package integration

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLifecycleConsumer(t *testing.T) {
	const revision = `{"uid":"order1","generation":2,"origin":"Create","providerUID":"provider","providerGeneration":3,"credentialVersion":"checked-a","account":"ACCT","region":"AWS_EU_CENTRAL_1","identifier":"PRODUCT.ORDERS","suite":"read-smoke-v1"}`
	const data = `
 {"apiVersion":"snowplane.hupe1980.github.io/v1alpha1","kind":"Schema",
 "metadata":{"namespace":"orders","uid":"order1","generation":2},
 "spec":{"providerRef":{"name":"orders","namespace":"platform"}},
 "status":{"observedGeneration":2,"conditions":[{"type":"Ready","status":"True","observedGeneration":2},{"type":"Synced","status":"True","observedGeneration":2}],
 "binding":{"identifier":"PRODUCT.ORDERS","origin":"Create","phase":"Managed","ownerUID":"order1","providerUID":"provider","account":"ACCT","region":"AWS_EU_CENTRAL_1"},
 "source":{"resourceUID":"order1","providerUID":"provider","providerGeneration":3,"credentialVersion":"checked-a","account":"ACCT","region":"AWS_EU_CENTRAL_1"},
 "comparison":{"observedGeneration":2,"outcome":"Match"}}}
 {"apiVersion":"snowplane.hupe1980.github.io/v1alpha1","kind":"ProviderConfig",
 "metadata":{"namespace":"platform","name":"orders","uid":"provider","generation":3},
 "status":{"observedGeneration":3,"credentialVersion":"checked-a","identity":{"account":"ACCT","region":"AWS_EU_CENTRAL_1"},"conditions":[{"type":"Ready","status":"True","observedGeneration":3}]}}
 `
	run := func(input string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), "jq", "-cse", "--argjson", "expected", revision, "-f", "../../hack/check-delivery.jq")
		cmd.Stdin = bytes.NewBufferString(input)
		return cmd.CombinedOutput()
	}
	key, err := run(data)
	require.NoError(t, err, string(key))
	require.Equal(t, `["order1",2,"provider",3,"checked-a","read-smoke-v1"]`, strings.TrimSpace(string(key)))
	repeat, err := run(data)
	require.NoError(t, err)
	require.Equal(t, key, repeat)
	// A co-located provider can omit its namespace. An interrupted or
	// repeated consumer receives no authority to alter the object.
	local := strings.Replace(data, `"providerRef":{"name":"orders","namespace":"platform"}`, `"providerRef":{"name":"orders"}`, 1)
	local = strings.Replace(local, `"namespace":"platform"`, `"namespace":"orders"`, 1)
	for range 2 {
		localKey, err := run(local)
		require.NoError(t, err)
		require.Equal(t, key, localKey)
		stale, err := run(strings.Replace(local, `"generation":2`, `"generation":3`, 1))
		require.Error(t, err)
		require.Empty(t, stale)
	}
	// Even two matching, refreshed observations cannot reuse a prior approval.
	for _, stale := range []string{
		strings.ReplaceAll(data, "checked-a", "checked-b"),
		strings.Replace(data, "checked-a", "checked-b", 1),
		strings.Replace(data, `"credentialVersion":"checked-a","identity"`, `"credentialVersion":"checked-b","identity"`, 1),
		strings.ReplaceAll(data, `"credentialVersion":"checked-a",`, ""),
	} {
		out, err := run(stale)
		require.Error(t, err)
		require.Empty(t, out)
	}
	for _, tc := range [][2]string{
		{`"uid":"order1"`, `"uid":"new"`}, {`"generation":2`, `"generation":3`},
		{`"origin":"Create"`, `"origin":"Adopt"`}, {"Managed", "Executing"}, {"Managed", "Held"},
		{"Match", "Change"}, {"Match", "Incomplete"}, {"True", "False"}, {"ACCT", "OTHER"},
		{`"generation":3`, `"generation":4`}, {`"spec":{`, `"spec":{"paused":true,`},
		{`"namespace":"platform"`, `"namespace":"other"`},
	} {
		out, err := run(strings.Replace(data, tc[0], tc[1], 1))
		require.Error(t, err, tc[0])
		require.Empty(t, out, tc[0])
	}
}
