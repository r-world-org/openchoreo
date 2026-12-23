// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package workflowrun

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	openchoreov1alpha1 "github.com/openchoreo/openchoreo/api/v1alpha1"
	argoproj "github.com/openchoreo/openchoreo/internal/dataplane/kubernetes/types/argoproj.io/workflow/v1alpha1"
)

func TestArtifactMetadata(t *testing.T) {
	workflow := &argoproj.Workflow{
		Status: argoproj.WorkflowStatus{
			Outputs: &argoproj.Outputs{Artifacts: argoproj.Artifacts{{Name: "summary"}}},
			Nodes: argoproj.Nodes{
				"z":     {Name: "run.upload", Outputs: &argoproj.Outputs{Artifacts: argoproj.Artifacts{{Name: "second", Deleted: true}}}},
				"a":     {Name: "run.build", Outputs: &argoproj.Outputs{Artifacts: argoproj.Artifacts{{Name: "first", Path: "/private/path"}}}},
				"empty": {},
			},
		},
	}
	entries, err := artifactMetadata(workflow)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	require.Equal(t, "first", entries[0].Name)
	require.Equal(t, "a", entries[0].NodeID)
	require.Equal(t, "run.build", entries[0].NodeName)
	require.True(t, entries[1].Deleted)
	require.Equal(t, "workflow", entries[2].Scope)
	data, err := json.Marshal(entries)
	require.NoError(t, err)
	require.NotContains(t, string(data), "/private/path")

	empty, err := artifactMetadata(&argoproj.Workflow{})
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	workflow.Status.OffloadNodeStatusVersion = "offloaded"
	_, err = artifactMetadata(workflow)
	require.Error(t, err)
	workflow.Status.OffloadNodeStatusVersion = ""
	workflow.Status.CompressedNodes = "compressed"
	_, err = artifactMetadata(workflow)
	require.Error(t, err)
}

func TestOwnsArtifactRuntime(t *testing.T) {
	run := &openchoreov1alpha1.WorkflowRun{ObjectMeta: metav1.ObjectMeta{
		Name: "run", Namespace: "tenant", UID: "run-uid",
	}}
	controller := true
	workflow := &argoproj.Workflow{ObjectMeta: metav1.ObjectMeta{
		Namespace: "tenant", OwnerReferences: []metav1.OwnerReference{{
			APIVersion: openchoreov1alpha1.GroupVersion.String(), Kind: "WorkflowRun",
			Name: run.Name, UID: run.UID, Controller: &controller,
		}},
	}}
	require.True(t, ownsArtifactRuntime(run, workflow))
	workflow.OwnerReferences[0].UID = "other-uid"
	require.False(t, ownsArtifactRuntime(run, workflow))

	workflow.Namespace = "runtime"
	workflow.OwnerReferences = nil
	workflow.Labels = map[string]string{
		"openchoreo.dev/workflowrun":           run.Name,
		"openchoreo.dev/workflowrun-namespace": run.Namespace,
		"openchoreo.dev/managed-by":            "workflowrun-controller",
	}
	require.True(t, ownsArtifactRuntime(run, workflow))
	workflow.Labels["openchoreo.dev/workflowrun-namespace"] = "another-tenant"
	require.False(t, ownsArtifactRuntime(run, workflow))
}
