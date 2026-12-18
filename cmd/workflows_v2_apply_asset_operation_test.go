package cmd

import (
	"strings"
	"testing"
)

func assetSpec(task map[string]any) *composeSpec {
	task["ref"] = "asset"
	task["type"] = "asset"
	task["label"] = "Asset"
	return &composeSpec{
		Label:      "Asset flow",
		Alias:      "asset-flow",
		Category:   "EVALUATION",
		ExtraNodes: startNode,
		Tasks: []map[string]any{
			task,
			{"ref": "end", "type": "end", "label": "End"},
		},
		Edges: []map[string]any{{"from": "start", "to": "asset"}, {"from": "asset", "to": "end"}},
	}
}

func TestPreflightTasks_AssetOperations(t *testing.T) {
	for _, op := range []string{"", "write", "read", "delete"} {
		task := map[string]any{"lookupBy": "external_id"}
		if op != "" {
			task["operation"] = op
		}
		if err := preflightTasks(assetSpec(task)); err != nil {
			t.Errorf("operation %q must pass preflight, got: %v", op, err)
		}
	}
}

func TestPreflightTasks_RejectsUnknownAssetOperation(t *testing.T) {
	err := preflightTasks(assetSpec(map[string]any{"operation": "remove"}))
	if err == nil {
		t.Fatalf("an unknown asset operation must be refused before any task is POSTed")
	}
	if !strings.Contains(err.Error(), `"remove"`) || !strings.Contains(err.Error(), "delete") {
		t.Errorf("error should name the bad value and the valid ones, got: %v", err)
	}
}

func TestPreflightTasks_AssetDeleteWithSourcesConfigOnlyWarns(t *testing.T) {
	task := map[string]any{
		"operation":     "delete",
		"sourcesConfig": []any{map[string]any{"type": "asset_field", "key": "salesPrice"}},
	}
	if err := preflightTasks(assetSpec(task)); err != nil {
		t.Fatalf("sourcesConfig on a delete is ignored at runtime, so preflight only warns; got: %v", err)
	}
}
