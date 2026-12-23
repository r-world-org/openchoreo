// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package workflowrun

import (
	"context"
	"encoding/json"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	openchoreov1alpha1 "github.com/openchoreo/openchoreo/api/v1alpha1"
	argoproj "github.com/openchoreo/openchoreo/internal/dataplane/kubernetes/types/argoproj.io/workflow/v1alpha1"
)

// TerminateWorkflowRun requests native Argo termination of an existing runtime.
// It preserves the WorkflowRun and never reports that asynchronous shutdown is complete.
func (s *workflowRunService) TerminateWorkflowRun(
	ctx context.Context, namespaceName, runName, sourceUID string,
) (*openchoreov1alpha1.WorkflowRun, error) {
	run, err := s.GetWorkflowRun(ctx, namespaceName, runName)
	if err != nil {
		return nil, err
	}
	if sourceUID == "" || string(run.UID) != sourceUID || run.DeletionTimestamp != nil {
		return nil, fmt.Errorf("WorkflowRun UID does not match or the run is being deleted")
	}
	ref := run.Status.RunReference
	if ref == nil || ref.Name == "" || ref.Namespace == "" {
		return nil, fmt.Errorf("%w: %s", ErrWorkflowRunReferenceNotFound, runName)
	}
	if ref.APIVersion != "argoproj.io/v1alpha1" || ref.Kind != "Workflow" {
		return nil, fmt.Errorf("termination is not supported for runtime %s %s", ref.APIVersion, ref.Kind)
	}
	planeRef, err := s.resolveWorkflowPlaneRef(ctx, namespaceName, run.Spec.Workflow)
	if err != nil {
		return nil, err
	}
	wpClient, err := s.getWorkflowPlaneClient(ctx, namespaceName, planeRef)
	if err != nil {
		return nil, err
	}
	var workflow argoproj.Workflow
	if err := wpClient.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}, &workflow); err != nil {
		return nil, fmt.Errorf("failed to get Workflow runtime: %w", err)
	}
	if err := requestRuntimeTermination(ctx, wpClient, run, &workflow); err != nil {
		return nil, err
	}
	return run, nil
}

func requestRuntimeTermination(
	ctx context.Context, wpClient client.Client, run *openchoreov1alpha1.WorkflowRun, workflow *argoproj.Workflow,
) error {
	// Same-namespace owner references carry the WorkflowRun UID. Cross-namespace
	// resources must also carry the controller's explicit source UID label.
	if run.UID == "" || !ownsArtifactRuntime(run, workflow) ||
		(run.Namespace != workflow.Namespace && workflow.Labels["openchoreo.dev/workflowrun-uid"] != string(run.UID)) {
		return fmt.Errorf("Workflow runtime ownership UID could not be verified")
	}
	if workflow.DeletionTimestamp != nil || workflow.UID == "" || workflow.ResourceVersion == "" {
		return fmt.Errorf("Workflow runtime identity is incomplete or the runtime is being deleted")
	}
	if workflow.Spec.Shutdown == argoproj.ShutdownStrategyTerminate {
		return nil
	}
	if workflow.Spec.Shutdown != argoproj.ShutdownStrategyNone {
		return fmt.Errorf("Workflow runtime already has another shutdown strategy")
	}
	if workflow.Status.Phase != argoproj.WorkflowPending && workflow.Status.Phase != argoproj.WorkflowRunning {
		return fmt.Errorf("only a pending or running Workflow runtime can be terminated")
	}

	// Patch just the native shutdown field and require the exact runtime UID
	// and resource version observed above. A concurrent change fails closed.
	data, err := json.Marshal(map[string]any{
		"metadata": map[string]string{
			"uid":             string(workflow.UID),
			"resourceVersion": workflow.ResourceVersion,
		},
		"spec": map[string]string{"shutdown": string(argoproj.ShutdownStrategyTerminate)},
	})
	if err != nil {
		return err
	}
	if err := wpClient.Patch(ctx, workflow, client.RawPatch(types.MergePatchType, data)); err != nil {
		return fmt.Errorf("failed to request native Workflow termination: %w", err)
	}
	return nil
}
