// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package workflowrun

import (
	"context"
	"fmt"
	"sort"

	"k8s.io/apimachinery/pkg/types"

	openchoreov1alpha1 "github.com/openchoreo/openchoreo/api/v1alpha1"
	argoproj "github.com/openchoreo/openchoreo/internal/dataplane/kubernetes/types/argoproj.io/workflow/v1alpha1"
	"github.com/openchoreo/openchoreo/internal/openchoreo-api/models"
)

// GetWorkflowRunArtifacts returns metadata for runtime-reported output artifacts.
// It does not retrieve the contents or claim that retained objects still exist.
func (s *workflowRunService) GetWorkflowRunArtifacts(ctx context.Context, namespaceName, runName string) ([]models.WorkflowRunArtifactEntry, error) {
	run, err := s.GetWorkflowRun(ctx, namespaceName, runName)
	if err != nil {
		return nil, err
	}
	ref := run.Status.RunReference
	if ref == nil || ref.Name == "" || ref.Namespace == "" {
		return nil, fmt.Errorf("%w: %s", ErrWorkflowRunReferenceNotFound, runName)
	}
	if ref.APIVersion != "argoproj.io/v1alpha1" || ref.Kind != "Workflow" {
		return nil, fmt.Errorf("artifact metadata is not supported for runtime %s %s", ref.APIVersion, ref.Kind)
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
		return nil, fmt.Errorf("failed to get artifact metadata from workflow plane: %w", err)
	}
	if !ownsArtifactRuntime(run, &workflow) {
		return nil, fmt.Errorf("workflow runtime ownership does not match WorkflowRun")
	}
	return artifactMetadata(&workflow)
}

// Match the ownership convention used by the WorkflowRun controller.
func ownsArtifactRuntime(run *openchoreov1alpha1.WorkflowRun, workflow *argoproj.Workflow) bool {
	if run.Namespace == workflow.Namespace {
		for _, owner := range workflow.OwnerReferences {
			if owner.Controller != nil && *owner.Controller && owner.Kind == "WorkflowRun" &&
				owner.APIVersion == openchoreov1alpha1.GroupVersion.String() &&
				owner.Name == run.Name && owner.UID == run.UID && run.UID != "" {
				return true
			}
		}
		return false
	}
	return workflow.Labels["openchoreo.dev/workflowrun"] == run.Name &&
		workflow.Labels["openchoreo.dev/workflowrun-namespace"] == run.Namespace &&
		workflow.Labels["openchoreo.dev/managed-by"] == "workflowrun-controller"
}

func artifactMetadata(workflow *argoproj.Workflow) ([]models.WorkflowRunArtifactEntry, error) {
	if workflow.Status.OffloadNodeStatusVersion != "" || workflow.Status.CompressedNodes != "" {
		return nil, fmt.Errorf("complete artifact metadata unavailable: runtime node status is compressed or offloaded")
	}
	entries := make([]models.WorkflowRunArtifactEntry, 0)
	for _, artifact := range workflow.Status.Outputs.GetArtifacts() {
		entries = append(entries, models.WorkflowRunArtifactEntry{
			Name: artifact.Name, Scope: "workflow", Deleted: artifact.Deleted,
		})
	}
	for id, node := range workflow.Status.Nodes {
		for _, artifact := range node.Outputs.GetArtifacts() {
			entries = append(entries, models.WorkflowRunArtifactEntry{
				Name: artifact.Name, Scope: "node", NodeID: id, NodeName: node.Name, Deleted: artifact.Deleted,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.NodeID != b.NodeID {
			return a.NodeID < b.NodeID
		}
		return a.Name < b.Name
	})
	return entries, nil
}
