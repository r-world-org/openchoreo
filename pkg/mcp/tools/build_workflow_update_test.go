// Copyright 2026 The OpenChoreo Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBuildUpdateWorkflowIsNamespaceScoped(t *testing.T) {
	handler := NewMockCoreToolsetHandler()
	session := setupTestServerWithToolset(t, &Toolsets{
		BuildToolset:         handler,
		WorkflowAdminToolset: handler,
	})
	defer session.Close()

	ctx := context.Background()
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	var updateTool *mcp.Tool
	for _, tool := range listed.Tools {
		if tool.Name == "update_workflow" {
			updateTool = tool
			break
		}
	}
	if updateTool == nil {
		t.Fatal("update_workflow is not registered in the Build toolset")
	}
	schema, ok := updateTool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("expected schema map, got %T", updateTool.InputSchema)
	}
	required := map[string]bool{}
	switch values := schema["required"].(type) {
	case []string:
		for _, value := range values {
			required[value] = true
		}
	case []any:
		for _, value := range values {
			if name, ok := value.(string); ok {
				required[name] = true
			}
		}
	}
	for _, name := range []string{"namespace_name", "name", "spec"} {
		if !required[name] {
			t.Errorf("namespace-scoped update_workflow must require %q; required=%v", name, schema["required"])
		}
	}

	invalid, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_workflow",
		Arguments: map[string]any{
			"name": "my-workflow",
			"spec": map[string]any{},
		},
	})
	if err != nil {
		t.Fatalf("CallTool protocol error: %v", err)
	}
	if invalid == nil || !invalid.IsError {
		t.Fatal("update_workflow must reject calls without namespace_name")
	}
	if len(handler.calls["UpdateWorkflow"]) != 0 {
		t.Fatalf("handler must not be called without namespace_name: %v", handler.calls["UpdateWorkflow"])
	}

	valid, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_workflow",
		Arguments: map[string]any{
			"namespace_name": testNamespaceName,
			"name":           "my-workflow",
			"spec":           map[string]any{},
		},
	})
	if err != nil {
		t.Fatalf("CallTool protocol error: %v", err)
	}
	if valid == nil || valid.IsError {
		t.Fatalf("valid namespace-scoped update failed: %+v", valid)
	}
	calls := handler.calls["UpdateWorkflow"]
	if len(calls) != 1 {
		t.Fatalf("expected one UpdateWorkflow handler call, got %d", len(calls))
	}
	args := calls[0].([]interface{})
	if args[0] != testNamespaceName || args[1] == nil {
		t.Fatalf("unexpected UpdateWorkflow handler arguments: %v", args)
	}
}
