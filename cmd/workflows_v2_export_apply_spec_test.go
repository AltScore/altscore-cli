package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleExportBundle = `{
  "exportVersion": "1.0",
  "sourceAlias": "scoring-pipeline",
  "sourceVersion": 4,
  "workflow": {
    "label": "Scoring pipeline",
    "description": "fetch then score",
    "category": "EVALUATION",
    "inputVariables": {"borrower_id": {"type": "string", "required": true}},
    "customVariables": {},
    "nodes": [
      {"nodeId": "start", "type": "start", "label": "Start", "taskAlias": "start-aaaaaa"},
      {"nodeId": "fetch-ecu-111111", "type": "altdata-enrichment", "label": "Fetch ECU",
       "taskAlias": "fetch-ecu-111111", "taskVersion": 1, "position": {"x": 100, "y": 200},
       "data": {"inputMappings": {"borrower_id": "inputs.borrower_id"}}},
      {"nodeId": "score-222222", "type": "scorecard", "label": "Score",
       "taskAlias": "score-222222", "taskVersion": 2, "data": {}},
      {"nodeId": "end-333333", "type": "end", "label": "End", "taskAlias": "end-333333"}
    ],
    "edges": [
      {"id": "e1", "sourceNodeId": "start", "targetNodeId": "fetch-ecu-111111"},
      {"id": "e2", "sourceNodeId": "fetch-ecu-111111", "targetNodeId": "score-222222"},
      {"id": "e3", "sourceNodeId": "score-222222", "targetNodeId": "end-333333", "sourceHandle": "out_success", "label": "ok"}
    ]
  },
  "tasks": [
    {"alias": "start-aaaaaa", "type": "start", "label": "Start"},
    {"alias": "fetch-ecu-111111", "specRef": "fetch-ecu", "workflowAlias": "scoring-pipeline",
     "type": "altdata-enrichment", "label": "Fetch ECU",
     "sourcesConfig": [{"sourceId": "ECU-PUB-0002", "version": "v1"}],
     "borrowerIdField": "borrower_id",
     "inputMappings": {"borrower_id": "inputs.borrower_id"}},
    {"alias": "score-222222", "specRef": "score", "workflowAlias": "scoring-pipeline",
     "type": "scorecard", "label": "Score",
     "scorecardConfig": {"scorecardCode": "sc-001", "inputMappings": {"x": "task_outputs.fetch-ecu-111111.score"}}},
    {"alias": "end-333333", "specRef": "end", "workflowAlias": "scoring-pipeline",
     "type": "end", "label": "End",
     "endConfig": {"pdfConfig": {"enabled": true, "sourcesConfig": []}}}
  ],
  "scorecards": [{"code": "sc-001"}]
}`

func specNodesByRef(t *testing.T, spec map[string]any) map[string]map[string]any {
	t.Helper()
	nodes, _ := spec["nodes"].([]map[string]any)
	byRef := map[string]map[string]any{}
	for _, n := range nodes {
		ref, _ := n["ref"].(string)
		if ref == "" {
			t.Errorf("node without ref: %v", n)
		}
		byRef[ref] = n
	}
	return byRef
}

func specEdgeEndpoints(t *testing.T, spec map[string]any) []string {
	t.Helper()
	edges, _ := spec["edges"].([]map[string]any)
	out := make([]string, 0, len(edges))
	for _, e := range edges {
		from, _ := e["from"].(string)
		to, _ := e["to"].(string)
		out = append(out, from+"->"+to)
	}
	return out
}

func TestBundleToApplySpec_Shape(t *testing.T) {
	spec, err := bundleToApplySpec(json.RawMessage(sampleExportBundle), refFromSpecRef)
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}

	if spec["alias"] != "scoring-pipeline" {
		t.Errorf("alias = %v, want scoring-pipeline", spec["alias"])
	}
	if spec["label"] != "Scoring pipeline" {
		t.Errorf("label = %v", spec["label"])
	}
	if spec["category"] != "EVALUATION" {
		t.Errorf("category = %v", spec["category"])
	}
	if _, ok := spec["inputVariables"].(map[string]any)["borrower_id"]; !ok {
		t.Errorf("inputVariables.borrower_id missing")
	}
	if _, ok := spec["scorecards"]; ok {
		t.Errorf("scorecards array should not be present in apply-spec")
	}

	byRef := specNodesByRef(t, spec)
	if len(byRef) != 4 {
		t.Fatalf("nodes = %d, want 4 (%v)", len(byRef), byRef)
	}

	fetch := byRef["fetch-ecu"]
	if fetch == nil {
		t.Fatalf("fetch node should be keyed by its specRef; got refs %v", keysOfNodes(byRef))
	}
	if fetch["type"] != "altdata-enrichment" {
		t.Errorf("fetch type = %v", fetch["type"])
	}
	if _, ok := fetch["sourcesConfig"]; !ok {
		t.Errorf("fetch sourcesConfig not inlined: %v", fetch)
	}
	if im, ok := fetch["inputMappings"].(map[string]any); !ok || im["borrower_id"] != "inputs.borrower_id" {
		t.Errorf("fetch inputMappings missing/wrong: %v", fetch["inputMappings"])
	}
	for _, k := range []string{"alias", "specRef", "workflowAlias", "nodeId", "taskAlias", "taskVersion"} {
		if _, present := fetch[k]; present {
			t.Errorf("fetch should not carry %q", k)
		}
	}
	if pos, _ := fetch["position"].(map[string]any); pos == nil || pos["x"] != float64(100) || pos["y"] != float64(200) {
		t.Errorf("fetch position not carried: %v", fetch["position"])
	}

	start := byRef["start-aaaaaa"]
	if start == nil {
		t.Fatalf("start node should fall back to its alias; got refs %v", keysOfNodes(byRef))
	}
	if start["type"] != "start" {
		t.Errorf("start type = %v", start["type"])
	}
	if _, ok := byRef["score"]["scorecardConfig"]; !ok {
		t.Errorf("score scorecardConfig not inlined")
	}
	if _, ok := byRef["end"]["endConfig"]; !ok {
		t.Errorf("end endConfig not inlined")
	}

	got := specEdgeEndpoints(t, spec)
	want := []string{"start-aaaaaa->fetch-ecu", "fetch-ecu->score", "score->end"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("edges = %v, want %v", got, want)
	}
	edges, _ := spec["edges"].([]map[string]any)
	last := edges[2]
	if last["sourceHandle"] != "out_success" || last["label"] != "ok" || last["id"] != "e3" {
		t.Errorf("edge handle/label/id not preserved: %v", last)
	}
}

func TestBundleToApplySpec_AliasModeKeepsAliases(t *testing.T) {
	spec, err := bundleToApplySpec(json.RawMessage(sampleExportBundle), refFromAlias)
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	byRef := specNodesByRef(t, spec)
	for _, alias := range []string{"start-aaaaaa", "fetch-ecu-111111", "score-222222", "end-333333"} {
		if byRef[alias] == nil {
			t.Errorf("alias mode should key node by %q; got %v", alias, keysOfNodes(byRef))
		}
	}
	if byRef["fetch-ecu"] != nil {
		t.Errorf("alias mode must not use the specRef as ref")
	}
	got := specEdgeEndpoints(t, spec)
	want := []string{"start-aaaaaa->fetch-ecu-111111", "fetch-ecu-111111->score-222222", "score-222222->end-333333"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("edges = %v, want %v", got, want)
	}
}

func TestBundleToApplySpec_UnknownEdgeEndpointIsAnError(t *testing.T) {
	bundle := strings.Replace(sampleExportBundle, `"targetNodeId": "end-333333"`, `"targetNodeId": "ghost-999999"`, 1)
	spec, err := bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef)
	if err == nil {
		t.Fatalf("expected a dangling edge to be refused, got spec with edges %v", specEdgeEndpoints(t, spec))
	}
	for _, want := range []string{"ghost-999999", "e3", "targetNodeId"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q; got: %v", want, err)
		}
	}
}

func TestBundleToApplySpec_RoundTripsToComposeSpec(t *testing.T) {
	spec, err := bundleToApplySpec(json.RawMessage(sampleExportBundle), refFromSpecRef)
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	out, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if err := detectLegacySpecShape(out); err != nil {
		t.Fatalf("detectLegacySpecShape rejected the apply-spec: %v", err)
	}

	var parsed composeSpec
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("apply could not parse the emitted spec: %v", err)
	}
	if parsed.Label == "" {
		t.Errorf("parsed label empty")
	}
	if len(parsed.Nodes) != 4 {
		t.Fatalf("parsed nodes = %d, want 4", len(parsed.Nodes))
	}

	refs := map[string]bool{}
	for _, n := range parsed.Nodes {
		ref, _ := n["ref"].(string)
		refs[ref] = true
		for _, k := range []string{"alias", "nodeId", "taskId", "taskVersion", "specRef", "workflowAlias"} {
			if _, present := n[k]; present {
				t.Errorf("node %q carries server-owned key %q", ref, k)
			}
		}
		if typ, _ := n["type"].(string); typ == "start" {
			parsed.ExtraNodes = append(parsed.ExtraNodes, n)
		} else {
			parsed.Tasks = append(parsed.Tasks, n)
		}
	}
	if len(parsed.ExtraNodes) != 1 {
		t.Errorf("graph-only nodes = %d, want 1 (start)", len(parsed.ExtraNodes))
	}
	if len(parsed.Tasks) != 3 {
		t.Errorf("task-bearing nodes = %d, want 3 (fetch/score/end)", len(parsed.Tasks))
	}
	for _, e := range parsed.Edges {
		for _, side := range []string{"from", "to"} {
			if v, _ := e[side].(string); !refs[v] {
				t.Errorf("edge %v: %s %q names no node", e["id"], side, v)
			}
		}
	}
	if !specHasPinnedPositions(&parsed) {
		t.Errorf("exported positions should pin the canvas for apply")
	}
}

func keysOfNodes(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestBundleToApplySpec_WarnsOnDeprecatedNodeType(t *testing.T) {
	bundle := strings.Replace(sampleExportBundle,
		`"type": "scorecard", "label": "Score",
       "taskAlias": "score-222222"`,
		`"type": "webhook", "label": "Score",
       "taskAlias": "score-222222"`, 1)
	if bundle == sampleExportBundle {
		t.Fatal("fixture edit did not apply -- the sample bundle's node shape changed")
	}

	var spec map[string]any
	var err error
	stderr := captureStderr(t, func() { spec, err = bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef) })
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	if !strings.Contains(stderr, "DEPRECATED") || !strings.Contains(stderr, "webhook") {
		t.Errorf("apply-spec export must warn about the deprecated node type, got: %q", stderr)
	}
	if !strings.Contains(stderr, "carries them forward") || !strings.Contains(stderr, "NEW alias") {
		t.Errorf("the warning must distinguish re-applying in place from applying under a new alias, got: %q", stderr)
	}
	if got := specNodesByRef(t, spec)["score"]["type"]; got != "webhook" {
		t.Errorf("node type = %v, want the original webhook (the export must not rewrite the graph)", got)
	}

	quiet := captureStderr(t, func() { _, err = bundleToApplySpec(json.RawMessage(bundle), refFromAlias) })
	if err != nil {
		t.Fatalf("bundleToApplySpec(refFromAlias): %v", err)
	}
	if strings.Contains(quiet, "DEPRECATED") {
		t.Errorf("diff's flatten must not warn, got: %q", quiet)
	}
}

// A node exported under its specRef must be referenced by that ref inside every body,
// or applying the spec as a NEW workflow leaves the reference on the original
// workflow's task and it resolves to null at run time.
func TestBundleToApplySpec_ReferencesFollowTheSpecRef(t *testing.T) {
	bundle := strings.Replace(sampleExportBundle,
		`"endConfig": {"pdfConfig": {"enabled": true, "sourcesConfig": []}}}`,
		`"endConfig": {"outputJson": "{\"s\": {{task_outputs.score-222222.total}}}", "pdfConfig": {"enabled": true, "sourcesConfig": []}},
     "branches": [{"conditions": [{"field": "entity.fetch-ecu-111111:item.x"}]}],
     "lookup": {"taskAlias": "score-222222"}}`, 1)
	bundle = strings.Replace(bundle, `"customVariables": {}`,
		`"customVariables": {"tot": {"expression": "task_outputs.score-222222.total * 2"}}`, 1)
	spec, err := bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef)
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	raw, _ := json.Marshal(spec)
	text := string(raw)
	for _, want := range []string{
		`task_outputs.fetch-ecu.score`,
		`task_outputs.score.total`,
		`entity.fetch-ecu:item.x`,
		`"taskAlias":"score"`,
		`task_outputs.score.total * 2`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("exported spec lacks %q", want)
		}
	}
	for _, alias := range []string{"fetch-ecu-111111", "score-222222", "end-333333"} {
		if strings.Contains(text, alias) {
			t.Errorf("exported spec still names the server alias %q", alias)
		}
	}
}

// HQ-2291: the canvas copy of a node's inputMappings can carry keys the task record (what
// runs) lacks. The spec must keep the task's mappings, and the export must say so on stderr.
func TestBundleToApplySpec_NotesCanvasMappingDrift(t *testing.T) {
	bundle := strings.Replace(sampleExportBundle,
		`"data": {"inputMappings": {"borrower_id": "inputs.borrower_id"}}`,
		`"data": {"inputMappings": {"borrower_id": "inputs.borrower_id", "form_data": "inputs.form_data"}}`, 1)
	if bundle == sampleExportBundle {
		t.Fatal("fixture edit did not apply -- the sample bundle's node shape changed")
	}

	var spec map[string]any
	var err error
	stderr := captureStderr(t, func() { spec, err = bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef) })
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	im, _ := specNodesByRef(t, spec)["fetch-ecu"]["inputMappings"].(map[string]any)
	if _, has := im["form_data"]; has || im["borrower_id"] != "inputs.borrower_id" {
		t.Errorf("spec must carry the task's mappings, not the canvas copy: %v", im)
	}
	if !strings.Contains(stderr, "fetch-ecu") || !strings.Contains(stderr, `inputMappings.form_data: "inputs.form_data" (canvas only, never runs)`) {
		t.Errorf("export must note the canvas-only mapping, got: %q", stderr)
	}

	quiet := captureStderr(t, func() { _, err = bundleToApplySpec(json.RawMessage(sampleExportBundle), refFromSpecRef) })
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	if strings.Contains(quiet, "canvas") {
		t.Errorf("an in-sync bundle must not warn, got: %q", quiet)
	}
}

// A backing task with no inputMappings runs none: the canvas copy must not be promoted into
// the spec (applying it would start running them). Only a node with no task falls back.
func TestBundleToApplySpec_TaskWithoutMappingsKeepsCanvasOut(t *testing.T) {
	bundle := strings.Replace(sampleExportBundle,
		`"borrowerIdField": "borrower_id",
     "inputMappings": {"borrower_id": "inputs.borrower_id"}},`,
		`"borrowerIdField": "borrower_id"},`, 1)
	if bundle == sampleExportBundle {
		t.Fatal("fixture edit did not apply -- the sample bundle's task shape changed")
	}

	var spec map[string]any
	var err error
	stderr := captureStderr(t, func() { spec, err = bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef) })
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	if im, has := specNodesByRef(t, spec)["fetch-ecu"]["inputMappings"]; has {
		t.Errorf("a task without inputMappings must not inherit the canvas copy, got %v", im)
	}
	if !strings.Contains(stderr, `inputMappings.borrower_id: "inputs.borrower_id" (canvas only, never runs)`) {
		t.Errorf("the canvas-only mapping must be noted, got: %q", stderr)
	}

	orphan := strings.Replace(sampleExportBundle, `"taskAlias": "fetch-ecu-111111", "taskVersion": 1,`, `"taskVersion": 1,`, 1)
	if orphan == sampleExportBundle {
		t.Fatal("fixture edit did not apply -- the sample bundle's node shape changed")
	}
	_ = captureStderr(t, func() { spec, err = bundleToApplySpec(json.RawMessage(orphan), refFromSpecRef) })
	if err != nil {
		t.Fatalf("bundleToApplySpec(orphan): %v", err)
	}
	var orphanNode map[string]any
	for _, n := range spec["nodes"].([]map[string]any) {
		if n["label"] == "Fetch ECU" {
			orphanNode = n
		}
	}
	if im, _ := orphanNode["inputMappings"].(map[string]any); im["borrower_id"] != "inputs.borrower_id" {
		t.Errorf("a node with no backing task keeps the canvas copy, got %v", orphanNode["inputMappings"])
	}
}
