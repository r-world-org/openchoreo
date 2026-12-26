// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package workflow

import (
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	openchoreov1alpha1 "github.com/openchoreo/openchoreo/api/v1alpha1"
	authzcore "github.com/openchoreo/openchoreo/internal/authz/core"
	"github.com/openchoreo/openchoreo/internal/openchoreo-api/services"
	"github.com/openchoreo/openchoreo/internal/openchoreo-api/services/testutil"
	"github.com/openchoreo/openchoreo/internal/openchoreo-api/services/workflow/mocks"
)

func newWorkflowAuthzSvc(pdp *testutil.CapturingPDP, internal Service) Service {
	return &workflowServiceWithAuthz{
		internal: internal,
		authz:    testutil.NewTestAuthzChecker(pdp),
	}
}

func TestUpdateWorkflow_AuthzCheckIncludesExactWorkflow(t *testing.T) {
	resource := &openchoreov1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: "r-native-ci-review"}}

	t.Run("allowed", func(t *testing.T) {
		pdp := testutil.AllowPDP()
		mockSvc := mocks.NewMockService(t)
		mockSvc.On("UpdateWorkflow", mock.Anything, "r-engineering", resource).Return(resource, nil)
		svc := newWorkflowAuthzSvc(pdp, mockSvc)

		result, err := svc.UpdateWorkflow(testutil.AuthzContext(), "r-engineering", resource)
		require.NoError(t, err)
		require.Equal(t, resource, result)
		require.Len(t, pdp.Captured, 1)
		testutil.RequireEvalRequest(t, pdp.Captured[0], authzcore.ActionUpdateWorkflow, resourceTypeWorkflow, resource.Name, authzcore.ResourceHierarchy{Namespace: "r-engineering"})
		require.Equal(t, "r-engineering/r-native-ci-review", pdp.Captured[0].Context.Resource.Workflow)
	})

	t.Run("denied", func(t *testing.T) {
		pdp := testutil.DenyPDP()
		mockSvc := mocks.NewMockService(t)
		svc := newWorkflowAuthzSvc(pdp, mockSvc)

		_, err := svc.UpdateWorkflow(testutil.AuthzContext(), "r-engineering", resource)
		require.ErrorIs(t, err, services.ErrForbidden)
		require.Len(t, pdp.Captured, 1)
		require.Equal(t, "r-engineering/r-native-ci-review", pdp.Captured[0].Context.Resource.Workflow)
	})
}


func TestGetWorkflow_AuthzCheckIncludesExactWorkflow(t *testing.T) {
	resource := &openchoreov1alpha1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: "r-native-ci-review"}}
	pdp := testutil.AllowPDP()
	mockSvc := mocks.NewMockService(t)
	mockSvc.On("GetWorkflow", mock.Anything, "r-engineering", "r-native-ci-review").Return(resource, nil)
	svc := newWorkflowAuthzSvc(pdp, mockSvc)

	result, err := svc.GetWorkflow(testutil.AuthzContext(), "r-engineering", "r-native-ci-review")
	require.NoError(t, err)
	require.Equal(t, resource, result)
	require.Len(t, pdp.Captured, 1)
	testutil.RequireEvalRequest(t, pdp.Captured[0], authzcore.ActionViewWorkflow, resourceTypeWorkflow, resource.Name, authzcore.ResourceHierarchy{Namespace: "r-engineering"})
	require.Equal(t, "r-engineering/r-native-ci-review", pdp.Captured[0].Context.Resource.Workflow)
}
