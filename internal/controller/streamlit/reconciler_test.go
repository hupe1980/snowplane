package streamlit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/hupe1980/snowplane/internal/utils/conditions"

	snowplanev1alpha1 "github.com/hupe1980/snowplane/api/v1alpha1"
	"github.com/hupe1980/snowplane/internal/clients/snowflake"
	"github.com/hupe1980/snowplane/internal/testutil"
)

func TestBuildAlterOptions_ExternalAccessIntegrations(t *testing.T) {
	t.Parallel()

	id := snowflake.NewSchemaObjectIdentifier("DB", "SCH", "MY_STREAMLIT")

	t.Run("NoEAI_NoChange", func(t *testing.T) {
		t.Parallel()

		obj := &snowplanev1alpha1.Streamlit{}
		obs := &snowflake.StreamlitObservation{
			ShowOutput: &snowplanev1alpha1.StreamlitShowOutput{},
		}

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.ExternalAccessIntegrations)
	})

	t.Run("EAI_MatchesDescribe_NoChange", func(t *testing.T) {
		t.Parallel()

		obj := &snowplanev1alpha1.Streamlit{
			Spec: snowplanev1alpha1.StreamlitSpec{
				ExternalAccessIntegrations: []string{"EAI_1", "EAI_2"},
			},
		}
		obs := &snowflake.StreamlitObservation{
			ShowOutput:     &snowplanev1alpha1.StreamlitShowOutput{},
			DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{ExternalAccessState: snowplanev1alpha1.StreamlitAccessIntegrations, ExternalAccessIntegrations: []string{"EAI_1", "EAI_2"}},
		}

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.ExternalAccessIntegrations)
	})

	t.Run("EAI_DiffersFromDescribe_SetsAlter", func(t *testing.T) {
		t.Parallel()

		obj := &snowplanev1alpha1.Streamlit{
			Spec: snowplanev1alpha1.StreamlitSpec{
				ExternalAccessIntegrations: []string{"EAI_1", "EAI_NEW"},
			},
		}
		obs := &snowflake.StreamlitObservation{
			ShowOutput:     &snowplanev1alpha1.StreamlitShowOutput{},
			DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{ExternalAccessState: snowplanev1alpha1.StreamlitAccessIntegrations, ExternalAccessIntegrations: []string{"EAI_1", "EAI_2"}},
		}

		opts := buildAlterOptions(obj, id, obs)
		require.NotNil(t, opts.ExternalAccessIntegrations, "ExternalAccessIntegrations should be set")
		assert.Equal(t, []string{"EAI_1", "EAI_NEW"}, *opts.ExternalAccessIntegrations)
	})

	t.Run("EAI_NoDescribeOutput_PreservesAccess", func(t *testing.T) {
		t.Parallel()

		obj := &snowplanev1alpha1.Streamlit{
			Spec: snowplanev1alpha1.StreamlitSpec{
				ExternalAccessIntegrations: []string{"EAI_1"},
			},
		}
		obs := &snowflake.StreamlitObservation{
			ShowOutput: &snowplanev1alpha1.StreamlitShowOutput{},
		}

		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.ExternalAccessIntegrations)
	})
}

func TestBuildAlterOptions_MainFile(t *testing.T) {
	t.Parallel()

	id := snowflake.NewSchemaObjectIdentifier("DB", "SCH", "MY_STREAMLIT")

	t.Run("SkippedWhenUnchanged", func(t *testing.T) {
		t.Parallel()
		obj := &snowplanev1alpha1.Streamlit{
			Spec: snowplanev1alpha1.StreamlitSpec{
				MainFile: testutil.Ptr("app.py"),
			},
		}
		obs := &snowflake.StreamlitObservation{
			ShowOutput:     &snowplanev1alpha1.StreamlitShowOutput{},
			DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{MainFile: "app.py"},
		}
		opts := buildAlterOptions(obj, id, obs)
		assert.Nil(t, opts.MainFile, "Should skip when MainFile matches")
	})

	t.Run("SentWhenChanged", func(t *testing.T) {
		t.Parallel()
		obj := &snowplanev1alpha1.Streamlit{
			Spec: snowplanev1alpha1.StreamlitSpec{
				MainFile: testutil.Ptr("new_app.py"),
			},
		}
		obs := &snowflake.StreamlitObservation{
			ShowOutput:     &snowplanev1alpha1.StreamlitShowOutput{},
			DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{MainFile: "old_app.py"},
		}
		opts := buildAlterOptions(obj, id, obs)
		require.NotNil(t, opts.MainFile, "MainFile should be set when changed")
		assert.Equal(t, "new_app.py", *opts.MainFile)
	})
}

func TestDetectDrift_MainFileDrift(t *testing.T) {
	t.Parallel()

	obj := &snowplanev1alpha1.Streamlit{
		Spec: snowplanev1alpha1.StreamlitSpec{
			Name:     "MY_STREAMLIT",
			MainFile: testutil.Ptr("new_app.py"),
		},
		Status: snowplanev1alpha1.StreamlitStatus{
			DatabaseName: "DB",
			SchemaName:   "SCH",
		},
	}

	obs := &snowflake.StreamlitObservation{
		ShowOutput: &snowplanev1alpha1.StreamlitShowOutput{
			Name:         "MY_STREAMLIT",
			DatabaseName: "DB",
			SchemaName:   "SCH",
		},
		DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{
			MainFile: "old_app.py",
		},
	}

	result := detectDrift(obj, obs)
	assert.True(t, result.HasDrift)
	assert.Contains(t, result.Summary(), "MAIN_FILE")
}

func TestStreamlitEntrypointCase(t *testing.T) {
	t.Parallel()
	obj := &snowplanev1alpha1.Streamlit{}
	obj.Spec.MainFile = testutil.Ptr("App.py")
	obs := &snowflake.StreamlitObservation{
		ShowOutput:     &snowplanev1alpha1.StreamlitShowOutput{},
		DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{MainFile: "app.py"},
	}
	opts := buildAlterOptions(obj, snowflake.NewSchemaObjectIdentifier("Db", "S", "Sales"), obs)
	assert.Equal(t, obj.Spec.MainFile, opts.MainFile)
	assert.Contains(t, detectDrift(obj, obs).Summary(), "MAIN_FILE")
}

func TestStreamlitViewerEvidenceIsIndependent(t *testing.T) {
	t.Parallel()
	obj := &snowplanev1alpha1.Streamlit{}
	obj.Generation = 7
	obs := &snowflake.StreamlitObservation{
		Exists:         true,
		ShowOutput:     &snowplanev1alpha1.StreamlitShowOutput{Name: "Sales", DatabaseName: "Db", SchemaName: "S"},
		DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{VersionState: snowplanev1alpha1.StreamlitLivePresent},
	}
	applyObservation(obj, obs)
	assert.True(t, conditions.IsTrue(obj, "LiveVersion"))
	viewer := conditions.Get(obj, "ViewerReady")
	require.NotNil(t, viewer, "ViewerReady must be explicit")
	assert.Equal(t, metav1.ConditionUnknown, viewer.Status)
	assert.Equal(t, obj.Generation, viewer.ObservedGeneration)
	obs.DescribeOutput = nil
	applyObservation(obj, obs)
	assert.Equal(t, snowplanev1alpha1.StreamlitVersionUnknown, obj.Status.DescribeOutput.VersionState)
	assert.False(t, conditions.IsTrue(obj, "LiveVersion"))
	assert.False(t, conditions.IsTrue(obj, "ViewerReady"))
}

func TestStreamlitReleaseFields(t *testing.T) {
	t.Parallel()
	obj := &snowplanev1alpha1.Streamlit{}
	obj.Spec.MainFile = new("main.py")
	obj.Spec.ExternalAccessIntegrations = []string{"Egress"}
	obj.Status.TrackedParameters = newAdapter(nil, nil, nil).ComputeTrackedParameters(obj)
	assert.Contains(t, obj.Status.TrackedParameters, "EXTERNAL_ACCESS_INTEGRATIONS")
	obj.Spec.MainFile, obj.Spec.ExternalAccessIntegrations = nil, nil
	obs := &snowflake.StreamlitObservation{
		DescribeOutput: &snowplanev1alpha1.StreamlitDescribeOutput{MainFile: "main.py", ExternalAccessState: snowplanev1alpha1.StreamlitAccessIntegrations, ExternalAccessIntegrations: []string{"Egress"}},
	}
	opts := buildAlterOptions(obj, snowflake.NewSchemaObjectIdentifier("Db", "S", "Sales"), obs)
	assert.Equal(t, []string{"EXTERNAL_ACCESS_INTEGRATIONS"}, opts.UnsetFields)
	obs.DescribeOutput.ExternalAccessState = snowplanev1alpha1.StreamlitAccessNone
	obs.DescribeOutput.ExternalAccessIntegrations = nil
	opts = buildAlterOptions(obj, snowflake.NewSchemaObjectIdentifier("Db", "S", "Sales"), obs)
	assert.False(t, opts.HasChanges())
	for _, access := range []snowplanev1alpha1.StreamlitAccessState{snowplanev1alpha1.StreamlitAccessUnknown, snowplanev1alpha1.StreamlitAccessSecrets} {
		obs.DescribeOutput.ExternalAccessState = access
		opts = buildAlterOptions(obj, snowflake.NewSchemaObjectIdentifier("Db", "S", "Sales"), obs)
		assert.False(t, opts.HasChanges())
	}
}
