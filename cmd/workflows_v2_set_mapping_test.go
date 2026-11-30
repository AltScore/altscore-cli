package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// HQ-2291: set-mapping used to edit only node.data.inputMappings, the canvas copy a run
// never reads. It must version the node's task in the same autosave and keep the copy in step.
func TestSetNodeMapping_WritesTheTaskThatRuns(t *testing.T) {
	const wf = `{"id":"wf-1","alias":"dd","version":3,"status":"DRAFT",
		"nodes":[{"nodeId":"end","taskAlias":"end-333333","type":"end",
		          "data":{"inputMappings":{"stale":"inputs.stale"}}},
		         {"nodeId":"loose","type":"http","data":{}}],
		"edges":[]}`
	const task = `{"id":"t-9","taskId":"t-9","alias":"end-333333","version":4,"isLatest":true,
		"previousVersionId":"t-8","createdAt":"2026-11-30T00:00:00","type":"end","label":"End",
		"endConfig":{"outputJson":{"ok":true}},"inputMappings":{"billable_id":"inputs.billable_id"},
		"versions":[{"id":"t-9","version":4}]}`

	var autosave map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v2/workflows/wf-1":
			_, _ = w.Write([]byte(wf))
		case r.Method == "GET" && r.URL.Path == "/v2/tasks/end-333333":
			_, _ = w.Write([]byte(task))
		case r.Method == "PUT" && r.URL.Path == "/v2/workflows/wf-1/autosave":
			raw, _ := io.ReadAll(r.Body)
			autosave = nil
			_ = json.Unmarshal(raw, &autosave)
			_, _ = w.Write([]byte(`{"workflowId":"wf-1","version":3,"status":"DRAFT","skippedTasks":[]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)

	var errb bytes.Buffer
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "end", "borrower_id", "inputs.contact_id", "string", false); err != nil {
		t.Fatalf("set: %v", err)
	}
	tasks, _ := autosave["tasks"].(map[string]any)
	body, _ := tasks["end-333333"].(map[string]any)
	if body == nil {
		t.Fatalf("the autosave must co-persist the node's task; body: %v", autosave)
	}
	im, _ := body["inputMappings"].(map[string]any)
	if im["borrower_id"] != "inputs.contact_id" || im["billable_id"] != "inputs.billable_id" {
		t.Errorf("task mappings must be the task's own plus the edit: %v", im)
	}
	if _, has := im["stale"]; has {
		t.Errorf("a canvas-only key must not be promoted into the task: %v", im)
	}
	if body["endConfig"] == nil || body["label"] != "End" || body["type"] != "end" {
		t.Errorf("a version write replaces the body, so the rest must be carried: %v", body)
	}
	for _, k := range []string{"id", "taskId", "alias", "version", "isLatest", "previousVersionId", "createdAt", "versions"} {
		if _, has := body[k]; has {
			t.Errorf("server-assigned field %q must be stripped", k)
		}
	}
	node := toMapSlice(autosave["nodes"])[0]
	canvas, _ := asMap(node["data"])["inputMappings"].(map[string]any)
	if canvas["borrower_id"] != "inputs.contact_id" {
		t.Errorf("the canvas copy must get the edit too: %v", canvas)
	}

	// --clear removes a key that only the task has (it ran, though the canvas hid it).
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "end", "billable_id", "", "string", true); err != nil {
		t.Fatalf("clear: %v", err)
	}
	im, _ = asMap(asMap(autosave["tasks"])["end-333333"])["inputMappings"].(map[string]any)
	if _, has := im["billable_id"]; has {
		t.Errorf("clear must drop the key from the task: %v", im)
	}
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "end", "nope", "", "string", true); err == nil {
		t.Error("clearing a key on neither copy must fail")
	}

	// A node without a task reference only has the canvas copy: written, but warned.
	errb.Reset()
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "loose", "x", "inputs.x", "string", false); err != nil {
		t.Fatalf("loose: %v", err)
	}
	if _, has := autosave["tasks"]; has {
		t.Errorf("no task to co-persist for a node without taskAlias: %v", autosave["tasks"])
	}
	if !strings.Contains(errb.String(), "does not run") {
		t.Errorf("expected a warning, got %q", errb.String())
	}
}

// A conditional must declare every mapped input in inputSchema, or apply's preflight refuses
// to re-apply an export of the workflow. set-mapping declares a new input, never retypes one.
func TestSetNodeMapping_ConditionalDeclaresTheInput(t *testing.T) {
	const wf = `{"id":"wf-1","alias":"dd","version":3,"status":"DRAFT",
		"nodes":[{"nodeId":"route","taskAlias":"route-111111","type":"conditional","data":{}}],
		"edges":[]}`
	const task = `{"alias":"route-111111","version":2,"type":"conditional","label":"Route",
		"inputSchema":{"score":{"type":"number"}},"inputMappings":{"score":"inputs.score"},
		"branches":[{"id":"b1","label":"Yes","conditions":{"operator":"AND","items":[
		  {"field":"score","operator":"greater_than","value":"5","valueType":"value"}]}}]}`

	var autosave map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v2/workflows/wf-1":
			_, _ = w.Write([]byte(wf))
		case r.Method == "GET" && r.URL.Path == "/v2/tasks/route-111111":
			_, _ = w.Write([]byte(task))
		case r.Method == "PUT" && r.URL.Path == "/v2/workflows/wf-1/autosave":
			raw, _ := io.ReadAll(r.Body)
			autosave = nil
			_ = json.Unmarshal(raw, &autosave)
			_, _ = w.Write([]byte(`{"workflowId":"wf-1","version":3,"status":"DRAFT","skippedTasks":[]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)

	schemaOf := func() map[string]any {
		return asMap(asMap(asMap(autosave["tasks"])["route-111111"])["inputSchema"])
	}

	var errb bytes.Buffer
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "route", "segment", "inputs.segment", "integer", false); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got := asMap(schemaOf()["segment"])["type"]; got != "integer" {
		t.Errorf("a new conditional input must be declared with --input-type: %v", schemaOf())
	}
	if got := asMap(schemaOf()["score"])["type"]; got != "number" {
		t.Errorf("existing declarations must be kept: %v", schemaOf())
	}
	if !strings.Contains(errb.String(), `declared "segment"`) {
		t.Errorf("expected a note on stderr, got %q", errb.String())
	}

	errb.Reset()
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "route", "score", "inputs.other", "string", false); err != nil {
		t.Fatalf("remap: %v", err)
	}
	if got := asMap(schemaOf()["score"])["type"]; got != "number" {
		t.Errorf("remapping a declared input must not retype it: %v", schemaOf())
	}
	if errb.Len() != 0 {
		t.Errorf("no note when nothing was declared, got %q", errb.String())
	}

	// The branch still reads score, so clearing the mapping keeps its declaration.
	if _, err := setNodeMapping(c, &errb, "wf-1", "tok", "", "route", "score", "", "string", true); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, has := schemaOf()["score"]; !has {
		t.Errorf("clear must not drop the declaration: %v", schemaOf())
	}
}
