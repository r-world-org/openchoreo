// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package mcphandlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	openchoreov1alpha1 "github.com/openchoreo/openchoreo/api/v1alpha1"
	workflowrunmocks "github.com/openchoreo/openchoreo/internal/openchoreo-api/services/workflowrun/mocks"
)

func retrySource() *openchoreov1alpha1.WorkflowRun {
	return &openchoreov1alpha1.WorkflowRun{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "failed-run",
			Namespace:  testNS,
			UID:        "source-uid",
			Generation: 2,
			Labels:     map[string]string{"custom": "value"},
			Finalizers: []string{"test-finalizer"},
		},
		Spec: openchoreov1alpha1.WorkflowRunSpec{
			Workflow: openchoreov1alpha1.WorkflowRunConfig{
				Name:       "fixture",
				Kind:       openchoreov1alpha1.WorkflowRefKindWorkflow,
				Parameters: &runtime.RawExtension{Raw: []byte(`{"commit":"abc123"}`)},
			},
		},
		Status: openchoreov1alpha1.WorkflowRunStatus{
			RunReference: &openchoreov1alpha1.ResourceReference{Name: "runtime"},
			Conditions: []metav1.Condition{
				{Type: "WorkflowFailed", Status: metav1.ConditionTrue, Reason: "WorkflowFailed", ObservedGeneration: 2},
				{
					Type: "WorkflowCompleted", Status: metav1.ConditionTrue,
					Reason: "WorkflowFailed", ObservedGeneration: 2,
				},
			},
		},
	}
}

func TestRetryWorkflowRunCreatesDistinctNativeRun(t *testing.T) {
	for _, kind := range []openchoreov1alpha1.WorkflowRefKind{
		openchoreov1alpha1.WorkflowRefKindWorkflow, openchoreov1alpha1.WorkflowRefKindClusterWorkflow, "",
	} {
		t.Run(string(kind), func(t *testing.T) {
			source := retrySource()
			source.Spec.Workflow.Kind = kind
			expectedKind := kind
			if kind == "" {
				expectedKind = openchoreov1alpha1.WorkflowRefKindClusterWorkflow
			}
			svc := workflowrunmocks.NewMockService(t)
			svc.EXPECT().GetWorkflowRun(mock.Anything, testNS, source.Name).Return(source, nil)
			matches := mock.MatchedBy(func(run *openchoreov1alpha1.WorkflowRun) bool {
				return run.Name == "new-run" &&
					run.Namespace == testNS &&
					run.UID == "" &&
					run.Spec.Workflow.Kind == expectedKind &&
					run.Spec.Workflow.Name == source.Spec.Workflow.Name &&
					string(run.Spec.Workflow.Parameters.Raw) == string(source.Spec.Workflow.Parameters.Raw) &&
					run.Spec.Workflow.Parameters != source.Spec.Workflow.Parameters &&
					run.Labels["custom"] == "value" &&
					run.Annotations["openchoreo.dev/retry-of-uid"] == string(source.UID) &&
					run.Status.RunReference == nil && len(run.Finalizers) == 0
			})
			svc.EXPECT().CreateWorkflowRun(mock.Anything, testNS, matches).Return(&openchoreov1alpha1.WorkflowRun{
				ObjectMeta: metav1.ObjectMeta{Name: "new-run", UID: "new-uid"},
			}, nil)
			h := newTestHandler(withWorkflowRunService(svc))
			_, err := h.RetryWorkflowRun(context.Background(), testNS, source.Name, string(source.UID), "new-run")
			require.NoError(t, err)
		})
	}
}

func TestRetryWorkflowRunRejectsUnsafeSource(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*openchoreov1alpha1.WorkflowRun)
	}{
		{"wrong UID", func(r *openchoreov1alpha1.WorkflowRun) { r.UID = "other" }},
		{"no runtime", func(r *openchoreov1alpha1.WorkflowRun) { r.Status.RunReference = nil }},
		{"not failed", func(r *openchoreov1alpha1.WorkflowRun) { r.Status.Conditions = nil }},
		{"stale generation", func(r *openchoreov1alpha1.WorkflowRun) { r.Generation++ }},
		{"not completed", func(r *openchoreov1alpha1.WorkflowRun) { r.Status.Conditions = r.Status.Conditions[:1] }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source := retrySource()
			tt.mutate(source)
			svc := workflowrunmocks.NewMockService(t)
			svc.EXPECT().GetWorkflowRun(mock.Anything, testNS, source.Name).Return(source, nil)
			h := newTestHandler(withWorkflowRunService(svc))
			_, err := h.RetryWorkflowRun(context.Background(), testNS, source.Name, "source-uid", "new-run")
			require.Error(t, err)
		})
	}
}

func TestRetryWorkflowRunPropagatesServiceDenial(t *testing.T) {
	denied := errors.New("forbidden")
	t.Run("source read denied", func(t *testing.T) {
		svc := workflowrunmocks.NewMockService(t)
		svc.EXPECT().GetWorkflowRun(mock.Anything, testNS, "failed-run").Return(nil, denied)
		h := newTestHandler(withWorkflowRunService(svc))
		_, err := h.RetryWorkflowRun(context.Background(), testNS, "failed-run", "source-uid", "new-run")
		require.ErrorIs(t, err, denied)
	})
	t.Run("target create denied", func(t *testing.T) {
		svc := workflowrunmocks.NewMockService(t)
		svc.EXPECT().GetWorkflowRun(mock.Anything, testNS, "failed-run").Return(retrySource(), nil)
		svc.EXPECT().CreateWorkflowRun(mock.Anything, testNS, mock.Anything).Return(nil, denied)
		h := newTestHandler(withWorkflowRunService(svc))
		_, err := h.RetryWorkflowRun(context.Background(), testNS, "failed-run", "source-uid", "new-run")
		require.ErrorIs(t, err, denied)
	})
}
