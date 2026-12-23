// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package workflowrun

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	openchoreov1alpha1 "github.com/openchoreo/openchoreo/api/v1alpha1"
	argoproj "github.com/openchoreo/openchoreo/internal/dataplane/kubernetes/types/argoproj.io/workflow/v1alpha1"
)

type terminationPatchClient struct {
	client.Client
	patchData []byte
	err       error
}

func (c *terminationPatchClient) Patch(
	_ context.Context, obj client.Object, patch client.Patch, _ ...client.PatchOption,
) error {
	if patch.Type() != types.MergePatchType {
		return errors.New("unexpected patch type")
	}
	data, err := patch.Data(obj)
	if err != nil {
		return err
	}
	c.patchData = data
	return c.err
}

func terminationFixture() (*openchoreov1alpha1.WorkflowRun, *argoproj.Workflow) {
	run := &openchoreov1alpha1.WorkflowRun{ObjectMeta: metav1.ObjectMeta{
		Name: "run", Namespace: "source", UID: "source-uid",
	}}
	workflow := &argoproj.Workflow{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "runtime",
			Namespace:       "runtime-ns",
			UID:             "runtime-uid",
			ResourceVersion: "123",
			Labels: map[string]string{
				"openchoreo.dev/workflowrun":           run.Name,
				"openchoreo.dev/workflowrun-namespace": run.Namespace,
				"openchoreo.dev/workflowrun-uid":       string(run.UID),
				"openchoreo.dev/managed-by":            "workflowrun-controller",
			},
		},
		Status: argoproj.WorkflowStatus{Phase: argoproj.WorkflowRunning},
	}
	return run, workflow
}

func TestRequestRuntimeTermination(t *testing.T) {
	run, workflow := terminationFixture()
	c := &terminationPatchClient{}
	require.NoError(t, requestRuntimeTermination(context.Background(), c, run, workflow))
	require.JSONEq(t, `{"metadata":{"uid":"runtime-uid","resourceVersion":"123"},"spec":{"shutdown":"Terminate"}}`,
		string(c.patchData))
	require.Equal(t, argoproj.ShutdownStrategyNone, workflow.Spec.Shutdown)

	c.err = errors.New("conflict")
	require.ErrorIs(t, requestRuntimeTermination(context.Background(), c, run, workflow), c.err)
}

func TestRequestRuntimeTerminationRejectsUnsafeRuntime(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*argoproj.Workflow)
	}{
		{"missing ownership UID", func(w *argoproj.Workflow) { delete(w.Labels, "openchoreo.dev/workflowrun-uid") }},
		{"wrong ownership UID", func(w *argoproj.Workflow) { w.Labels["openchoreo.dev/workflowrun-uid"] = "other" }},
		{"terminal", func(w *argoproj.Workflow) { w.Status.Phase = argoproj.WorkflowSucceeded }},
		{"unknown phase", func(w *argoproj.Workflow) { w.Status.Phase = "" }},
		{"graceful stop", func(w *argoproj.Workflow) { w.Spec.Shutdown = argoproj.ShutdownStrategyStop }},
		{"missing version", func(w *argoproj.Workflow) { w.ResourceVersion = "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			run, workflow := terminationFixture()
			tt.mutate(workflow)
			c := &terminationPatchClient{}
			require.Error(t, requestRuntimeTermination(context.Background(), c, run, workflow))
			require.Empty(t, c.patchData)
		})
	}
}

func TestRequestRuntimeTerminationAlreadyRequested(t *testing.T) {
	run, workflow := terminationFixture()
	workflow.Spec.Shutdown = argoproj.ShutdownStrategyTerminate
	c := &terminationPatchClient{}
	require.NoError(t, requestRuntimeTermination(context.Background(), c, run, workflow))
	require.Empty(t, c.patchData)
}
