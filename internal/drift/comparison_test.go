package drift

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestComparisonRedaction(t *testing.T) {
	r := &Result{Changes: []FieldChange{
		{Field: "COMMENT", Desired: "canary text", Actual: "canary before"},
		{Field: "canary field", Desired: "canary secret"},
		{Field: "AUTO_RESUME", Desired: "false"},
		{Field: "COMMENT"},
	}}
	c := Project(5, r, nil)
	require.Equal(t, Incomplete, c.Outcome)
	require.Equal(t, []string{"spec.autoResume", "spec.comment"}, c.Fields)
	data, err := json.Marshal(c)
	require.NoError(t, err)
	require.NotContains(t, string(data), "canary")
	require.NotContains(t, string(data), "false")
	r.HasImmutableViolation = true
	require.Equal(t, Conflict, Project(5, r, []string{"META"}).Outcome)
}

func TestComparisonLimits(t *testing.T) {
	r := &Result{}
	for key := range paths {
		r.Changes = append(r.Changes, FieldChange{Field: key})
	}
	c := Project(13, r, nil)
	data, err := json.Marshal(c)
	require.NoError(t, err)
	require.LessOrEqual(t, len(data), 4096)
	require.LessOrEqual(t, len(c.Fields), 32)
	require.Equal(t, len(paths) > 32, c.Truncated)
	require.Equal(t, Match, Project(1, &Result{}, nil).Outcome)
	require.Equal(t, Incomplete, Project(1, &Result{}, []string{"DATA_RETENTION_TIME_IN_DAYS"}).Outcome)
}
