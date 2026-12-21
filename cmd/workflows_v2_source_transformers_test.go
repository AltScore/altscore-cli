package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A DTO as GET /v2/workflows/sources/{sid}/transformers/{ver}/{alias} returns it (fictitious).
const sampleTransformerDTO = `{
  "id": "0b8f6a8e-1111-4c2a-9d7e-000000000001",
  "sourceId": "ECU-PUB-0002",
  "sourceVersion": "v1",
  "alias": "riesgo_kyc",
  "name": "Riesgo KYC",
  "description": "Score y deudas vencidas",
  "code": "output = {'score': data['score']}\n",
  "fields": [{"name": "score", "type": "integer"}],
  "tests": [
    {"name": "con deuda", "data": {"kind": "testCase", "ref": "tenant:con-deuda"},
     "check": {"mode": "fields", "expected": {"score": 712}}},
    {"name": "pegado", "data": {"kind": "inline", "content": {"data": {"score": 500}}},
     "check": {"mode": "types_only"}}
  ],
  "reference": "transformed.ECU-PUB-0002.riesgo_kyc",
  "createdAt": "2026-12-01T10:00:00Z",
  "createdBy": "user-1",
  "updatedAt": null,
  "updatedBy": null
}`

func writeTransformerTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

type transformerRequestRecord struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// transformerServer answers every request with status/body and records what it got.
func transformerServer(t *testing.T, status int, body string, got *[]transformerRequestRecord) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec := transformerRequestRecord{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &rec.Body); err != nil {
				t.Errorf("request body is not JSON: %s", raw)
			}
		}
		*got = append(*got, rec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// get > spec.json > apply must round-trip: the DTO is a valid spec and the server-owned
// keys never travel back.
func TestTransformerSpec_GetOutputRoundTripsIntoApply(t *testing.T) {
	dir := t.TempDir()
	path := writeTransformerTemp(t, dir, "spec.json", sampleTransformerDTO)

	spec, err := readTransformerSpec(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := resolveTransformerKey(spec, transformerKey{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if key != (transformerKey{SourceID: "ECU-PUB-0002", Version: "v1", Alias: "riesgo_kyc"}) {
		t.Errorf("key = %+v", key)
	}
	body, err := spec.putBody()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	var sent map[string]any
	_ = json.Unmarshal(raw, &sent)
	for _, k := range []string{"id", "reference", "createdAt", "createdBy", "updatedAt", "updatedBy", "sourceId", "sourceVersion", "alias"} {
		if _, has := sent[k]; has {
			t.Errorf("PUT body carries %q: %s", k, raw)
		}
	}
	if sent["name"] != "Riesgo KYC" || sent["description"] != "Score y deudas vencidas" || sent["code"] != "output = {'score': data['score']}\n" {
		t.Errorf("PUT body: %s", raw)
	}
	if len(asSlice(sent["fields"])) != 1 || len(asSlice(sent["tests"])) != 2 {
		t.Errorf("fields/tests not carried: %s", raw)
	}
}

func TestTransformerSpec_CodeFileIsRelativeToTheSpec(t *testing.T) {
	dir := t.TempDir()
	writeTransformerTemp(t, dir, "riesgo.py", "output = {'score': 1}\n")
	path := writeTransformerTemp(t, dir, "spec.json", `{"sourceId":"CUS-0001","version":"v1","alias":"riesgo","name":"R","codeFile":"riesgo.py"}`)

	spec, err := readTransformerSpec(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Code != "output = {'score': 1}\n" {
		t.Errorf("code = %q", spec.Code)
	}
	if key, err := resolveTransformerKey(spec, transformerKey{}, true); err != nil || key.Version != "v1" {
		t.Errorf("`version` shorthand: %+v %v", key, err)
	}

	snake := writeTransformerTemp(t, dir, "snake.json", `{"name":"R","code_file":"riesgo.py"}`)
	if spec, err := readTransformerSpec(snake, nil); err != nil || spec.Code == "" {
		t.Errorf("code_file: %v %q", err, spec.Code)
	}

	both := writeTransformerTemp(t, dir, "both.json", `{"name":"R","code":"x = 1","codeFile":"riesgo.py"}`)
	if _, err := readTransformerSpec(both, nil); err == nil {
		t.Error("code and codeFile together must be refused")
	}
}

func TestGetCodeFileSplitRoundTrips(t *testing.T) {
	dir := t.TempDir()
	codePath := filepath.Join(dir, "riesgo_kyc.py")
	out, err := splitTransformerCode(json.RawMessage(sampleTransformerDTO), codePath)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	if _, has := m["code"]; has || m["codeFile"] != codePath {
		t.Fatalf("split spec: %s", out)
	}
	specPath := writeTransformerTemp(t, dir, "riesgo_kyc.json", string(out))
	spec, err := readTransformerSpec(specPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Code != "output = {'score': data['score']}\n" {
		t.Errorf("code after the round trip = %q", spec.Code)
	}
}

func TestResolveTransformerKey_FlagsAndProblems(t *testing.T) {
	spec := &transformerSpec{SourceID: "ECU-PUB-0002", SourceVersion: "v1", Alias: "riesgo_kyc"}
	if _, err := resolveTransformerKey(spec, transformerKey{Alias: "otro"}, true); err == nil || !strings.Contains(err.Error(), "disagrees") {
		t.Errorf("a flag contradicting the spec must be refused, got %v", err)
	}
	if key, err := resolveTransformerKey(spec, transformerKey{Alias: "riesgo_kyc"}, true); err != nil || key.Alias != "riesgo_kyc" {
		t.Errorf("an agreeing flag: %+v %v", key, err)
	}
	if _, err := resolveTransformerKey(&transformerSpec{SourceID: "X"}, transformerKey{}, false); err == nil || !strings.Contains(err.Error(), "version") {
		t.Errorf("missing version: %v", err)
	}
	for _, bad := range []string{"Riesgo", "riesgo-kyc", "1riesgo", "riesgo.kyc", ""} {
		if _, err := resolveTransformerKey(&transformerSpec{}, transformerKey{SourceID: "X", Version: "v1", Alias: bad}, true); err == nil {
			t.Errorf("alias %q accepted", bad)
		}
	}
	if _, err := resolveTransformerKey(&transformerSpec{}, transformerKey{SourceID: "X", Version: "v1"}, false); err != nil {
		t.Errorf("test/preview need no alias: %v", err)
	}
}

func TestTransformerSpec_PackageTestDataRefusedOffline(t *testing.T) {
	spec := &transformerSpec{Name: "R", Code: "output = {}",
		Tests: json.RawMessage(`[{"name":"real","data":{"kind":"package","ref":"pkg-1"}}]`)}
	if _, err := spec.putBody(); err == nil || !strings.Contains(err.Error(), "from-package") {
		t.Errorf("putBody: %v", err)
	}
	if _, err := spec.runTestsBody(); err == nil {
		t.Error("runTestsBody accepted a package test")
	}
	dup := &transformerSpec{Name: "R", Code: "output = {}",
		Tests: json.RawMessage(`[{"name":"a","data":{"kind":"inline","content":{}}},{"name":"a","data":{"kind":"inline","content":{}}}]`)}
	if _, err := dup.putBody(); err == nil {
		t.Error("duplicate test names accepted")
	}
	if _, err := (&transformerSpec{Code: "output = {}"}).putBody(); err == nil {
		t.Error("a spec without name accepted")
	}
}

func TestApplySourceTransformer_PutsToTheKeyedPath(t *testing.T) {
	var got []transformerRequestRecord
	srv := transformerServer(t, 200, sampleTransformerDTO, &got)
	c := newTestClient(t, srv.URL)
	key := transformerKey{SourceID: "ECU-PUB-0002", Version: "v1", Alias: "riesgo_kyc"}
	body := map[string]any{"name": "Riesgo KYC", "code": "output = {}"}

	data, err := applySourceTransformer(c, key, body, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Method != "PUT" || got[0].Path != "/v2/workflows/sources/ECU-PUB-0002/transformers/v1/riesgo_kyc" {
		t.Fatalf("request: %+v", got)
	}
	if got[0].Body["name"] != "Riesgo KYC" {
		t.Errorf("body: %v", got[0].Body)
	}
	if !strings.Contains(string(data), `"reference"`) {
		t.Errorf("DTO not returned: %s", data)
	}
}

func TestApplySourceTransformer_TestsFailedPrintsTheReport(t *testing.T) {
	refusal := `{"code":"BadInputError","message":"bad input","details":{
	  "errorSubCode":"SOURCE_TRANSFORMER_TESTS_FAILED",
	  "message":"2 of 3 tests failed, so the transformer was not saved",
	  "tests":{"total":3,"passed":1,"failed":2,"results":[
	    {"name":"ok","passed":true,"durationMs":10,"output":{"score":712}},
	    {"name":"con deuda","passed":false,"durationMs":12,"output":{"score":0},
	     "mismatches":[{"field":"vencidas.0.monto","expected":150.5,"got":null}]},
	    {"name":"roto","passed":false,"durationMs":3,"error":"KeyError: 'score'"}]}}}`
	var got []transformerRequestRecord
	srv := transformerServer(t, 400, refusal, &got)
	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer

	_, err := applySourceTransformer(c, transformerKey{SourceID: "ECU-PUB-0002", Version: "v1", Alias: "riesgo_kyc"},
		map[string]any{"name": "R", "code": "x"}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "NOT saved") || !strings.Contains(err.Error(), "2 of 3") {
		t.Fatalf("err = %v", err)
	}
	report := stderr.String()
	for _, want := range []string{
		"# tests: 1/3 passed, 2 failed",
		"PASS  ok (10 ms)",
		"FAIL  con deuda (12 ms)",
		"vencidas.0.monto: expected 150.5, got null",
		"FAIL  roto",
		"error: KeyError: 'score'",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

func TestApplySourceTransformer_OtherRefusalsKeepTheServerSentence(t *testing.T) {
	var got []transformerRequestRecord
	srv := transformerServer(t, 400, `{"code":"BadInputError","message":"bad input","details":{"errorSubCode":"SOURCE_TRANSFORMER_INVALID_ALIAS","message":"A transformer alias must be lowercase","alias":"X"}}`, &got)
	c := newTestClient(t, srv.URL)
	_, err := applySourceTransformer(c, transformerKey{SourceID: "S", Version: "v1", Alias: "x"}, map[string]any{}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "SOURCE_TRANSFORMER_INVALID_ALIAS") || !strings.Contains(err.Error(), "must be lowercase") {
		t.Errorf("err = %v", err)
	}
}

func TestRunSourceTransformerTests_FailureExitsNonZero(t *testing.T) {
	var got []transformerRequestRecord
	srv := transformerServer(t, 200, `{"total":1,"passed":0,"failed":1,"results":[{"name":"a","passed":false,"durationMs":1,"mismatches":[{"field":null,"expected":{"a":1},"got":{"a":2}}]}]}`, &got)
	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	spec := &transformerSpec{Code: "output = {'a': 2}", Fields: json.RawMessage(`[{"name":"a","type":"integer"}]`),
		Tests: json.RawMessage(`[{"name":"a","data":{"kind":"inline","content":{}},"check":{"mode":"whole_output","expected":{"a":1}}}]`)}
	body, err := spec.runTestsBody()
	if err != nil {
		t.Fatal(err)
	}

	data, err := runSourceTransformerTests(c, transformerKey{SourceID: "ECU-PUB-0002", Version: "v1"}, body, &stderr)
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != 1 {
		t.Fatalf("want ExitCodeError{1}, got %v", err)
	}
	if data == nil {
		t.Error("the report must still be returned for stdout")
	}
	if got[0].Method != "POST" || got[0].Path != "/v2/workflows/sources/ECU-PUB-0002/transformers/v1/run-tests" {
		t.Errorf("request: %+v", got[0])
	}
	if _, has := got[0].Body["tests"]; !has || got[0].Body["code"] != "output = {'a': 2}" || got[0].Body["fields"] == nil {
		t.Errorf("body: %v", got[0].Body)
	}
	if !strings.Contains(stderr.String(), `output: expected {"a":1}, got {"a":2}`) {
		t.Errorf("whole-output mismatch not rendered:\n%s", stderr.String())
	}
}

func TestPreviewSourceTransformer_BodyAndFailure(t *testing.T) {
	spec := &transformerSpec{Code: "output = {}", Tests: json.RawMessage(sampleTestsJSON(t))}
	d, err := transformerPreviewData{test: "pegado"}.build(spec)
	if err != nil {
		t.Fatal(err)
	}
	if d["kind"] != "inline" || d["content"] == nil {
		t.Errorf("--test data: %v", d)
	}
	if _, err := (transformerPreviewData{test: "nope"}).build(spec); err == nil || !strings.Contains(err.Error(), "con deuda") {
		t.Errorf("unknown test must name the spec's tests: %v", err)
	}
	if _, err := (transformerPreviewData{testCase: "a", example: "b"}).build(spec); err == nil {
		t.Error("two response flags accepted")
	}
	if d, _ := (transformerPreviewData{pkg: "pkg-1"}).build(nil); d["kind"] != "package" || d["ref"] != "pkg-1" {
		t.Errorf("--package: %v", d)
	}
	inline := writeTransformerTemp(t, t.TempDir(), "resp.json", `{"data":{"score":1}}`)
	if d, err := (transformerPreviewData{inline: inline}).build(nil); err != nil || asMap(d["content"])["data"] == nil {
		t.Errorf("--inline: %v %v", d, err)
	}

	var got []transformerRequestRecord
	srv := transformerServer(t, 200, `{"success":false,"durationMs":4,"error":"NameError: name 'x' is not defined"}`, &got)
	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	data, err := previewSourceTransformer(c, transformerKey{SourceID: "CUS-0001", Version: "v1"},
		map[string]any{"code": "output = x", "data": map[string]any{"kind": "testCase", "ref": "tenant:a"}}, &stderr)
	var ec *ExitCodeError
	if !errors.As(err, &ec) || data == nil {
		t.Fatalf("a failed preview must return the result and a non-zero exit: %v %s", err, data)
	}
	if got[0].Path != "/v2/workflows/sources/CUS-0001/transformers/v1/preview" || asMap(got[0].Body["data"])["kind"] != "testCase" {
		t.Errorf("request: %+v", got[0])
	}
	if !strings.Contains(stderr.String(), "NameError") {
		t.Errorf("stderr: %s", stderr.String())
	}
}

func sampleTestsJSON(t *testing.T) string {
	t.Helper()
	var dto map[string]json.RawMessage
	if err := json.Unmarshal([]byte(sampleTransformerDTO), &dto); err != nil {
		t.Fatal(err)
	}
	return string(dto["tests"])
}

func TestPreviewSourceTransformer_PackageNeedsBorrowersRead(t *testing.T) {
	var got []transformerRequestRecord
	srv := transformerServer(t, 403, `{"code":"UnauthorizedError","message":"unauthorized","details":{"requiredPermission":"borrowers.read"}}`, &got)
	c := newTestClient(t, srv.URL)
	_, err := previewSourceTransformer(c, transformerKey{SourceID: "S", Version: "v1"},
		map[string]any{"code": "x", "data": map[string]any{"kind": "package", "ref": "p"}}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "borrowers.read") {
		t.Errorf("err = %v", err)
	}
}

func TestDeleteSourceTransformer_InUseListsTheNodes(t *testing.T) {
	var got []transformerRequestRecord
	srv := transformerServer(t, 409, `{"code":"ConflictError","message":"conflict error","details":{
	  "errorSubCode":"SOURCE_TRANSFORMER_IN_USE","message":"Transformer 'riesgo_kyc' is selected by 1 node(s)",
	  "usages":[{"taskAlias":"kyc-fetch","taskLabel":"KYC","taskVersion":3,"sourceVersion":"v1","transformers":["riesgo_kyc"]}]}}`, &got)
	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	err := deleteSourceTransformer(c, transformerKey{SourceID: "ECU-PUB-0002", Version: "v1", Alias: "riesgo_kyc"}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "NOT deleted") {
		t.Fatalf("err = %v", err)
	}
	if got[0].Method != "DELETE" || got[0].Path != "/v2/workflows/sources/ECU-PUB-0002/transformers/v1/riesgo_kyc" {
		t.Errorf("request: %+v", got[0])
	}
	if !strings.Contains(stderr.String(), "task kyc-fetch v3 (KYC), source version v1: riesgo_kyc") {
		t.Errorf("usages not listed:\n%s", stderr.String())
	}
}

func TestDeleteSourceTransformer_NoContent(t *testing.T) {
	var got []transformerRequestRecord
	srv := transformerServer(t, 204, ``, &got)
	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	if err := deleteSourceTransformer(c, transformerKey{SourceID: "S", Version: "v1", Alias: "a"}, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "Deleted transformer S/v1/a") {
		t.Errorf("stderr: %s", stderr.String())
	}
}

func TestSourceTransformersCommandTree(t *testing.T) {
	group := makeWfv2SourcesGroupCmd()
	tr, _, err := group.Find([]string{"transformers"})
	if err != nil || tr.Name() != "transformers" {
		t.Fatalf("transformers group: %v", err)
	}
	want := map[string]bool{"list": true, "get": true, "apply": true, "delete": true, "preview": true, "test": true, "usages": true}
	for _, c := range tr.Commands() {
		delete(want, c.Name())
	}
	if len(want) > 0 {
		t.Errorf("missing subcommands: %v", want)
	}
}

// sourcesConfig[].transformers is an untyped passthrough: apply's assembly must carry it
// to the server unchanged, and an alias equal to a node ref is not a residual ref.
func TestApplyAssembly_KeepsSourcesConfigTransformers(t *testing.T) {
	spec := &composeSpec{
		Alias:      "kyc-transformers",
		Label:      "KYC transformers",
		Category:   "EVALUATION",
		ExtraNodes: []map[string]any{{"ref": "start", "type": "start", "label": "Start"}},
		Tasks: []map[string]any{
			{"ref": "riesgo", "type": "altdata-enrichment", "label": "Riesgo",
				"inputKeys":     map[string]any{"personId": "{{personId}}"},
				"inputMappings": map[string]any{"personId": "inputs.person_id"},
				"sourcesConfig": []any{
					map[string]any{"sourceId": "ECU-PUB-0002", "version": "v1", "transformers": []any{"riesgo", "deudas_vencidas"}},
					map[string]any{"sourceId": "ECU-PUB-0014", "version": "v1"},
				}},
			{"ref": "end", "type": "end", "label": "End"},
		},
		Edges: []map[string]any{{"from": "start", "to": "riesgo"}, {"from": "riesgo", "to": "end"}},
	}
	if err := preflightTasks(spec); err != nil {
		t.Fatalf("preflight: %v", err)
	}
	capture := newComposeCapture()
	wf, err := composeWorkflowBody(nil, spec, true, false, true, false, false, true, capture)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	flat, err := buildFlatSpecForServer(wf, capture, "kyc-transformers")
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	for _, n := range flat["nodes"].([]map[string]any) {
		if n["ref"] == "riesgo" {
			node = n
		}
	}
	sources := asSlice(node["sourcesConfig"])
	if len(sources) != 2 {
		t.Fatalf("sourcesConfig: %v", node["sourcesConfig"])
	}
	tr := stringsOf(asSlice(asMap(sources[0])["transformers"]))
	if strings.Join(tr, ",") != "riesgo,deudas_vencidas" {
		t.Errorf("transformers = %v", tr)
	}
	if _, has := asMap(sources[1])["transformers"]; has {
		t.Errorf("a source without transformers gained the key: %v", sources[1])
	}

	// The residual-ref net with a NON-identity map: the alias "riesgo" equals the node ref.
	body := map[string]any{"sourcesConfig": []any{map[string]any{"sourceId": "ECU-PUB-0002", "transformers": []any{"riesgo"}}}}
	if err := validateNoResidualSpecRefs(body, map[string]string{"riesgo": "task-abc123"}, "test"); err != nil {
		t.Errorf("a transformer alias flagged as a residual ref: %v", err)
	}
}

func TestPreflight_SourceTransformerSelections(t *testing.T) {
	task := func(tr any) map[string]any {
		return map[string]any{"sourcesConfig": []any{map[string]any{"sourceId": "ECU-PUB-0002", "version": "v1", "transformers": tr}}}
	}
	if err := checkSourceTransformerSelections("n", task([]any{"riesgo_kyc"})); err != nil {
		t.Errorf("valid: %v", err)
	}
	if err := checkSourceTransformerSelections("n", task(nil)); err != nil {
		t.Errorf("null: %v", err)
	}
	if err := checkSourceTransformerSelections("n", map[string]any{"sourcesConfig": []any{map[string]any{"sourceId": "X"}}}); err != nil {
		t.Errorf("absent: %v", err)
	}
	for _, bad := range []any{"riesgo_kyc", []any{1}, []any{"Riesgo-KYC"}} {
		if err := checkSourceTransformerSelections("n", task(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// Export carries every task field, so a re-applied export keeps the selection.
func TestExportApplySpec_KeepsSourcesConfigTransformers(t *testing.T) {
	bundle := `{"sourceAlias":"kyc","workflow":{"label":"KYC","nodes":[
	  {"nodeId":"start","type":"start","label":"Start","taskAlias":"start-1"},
	  {"nodeId":"t1","type":"altdata-enrichment","label":"Riesgo","taskAlias":"riesgo-abc"}],"edges":[]},
	  "tasks":[{"alias":"start-1","type":"start","label":"Start"},
	           {"alias":"riesgo-abc","type":"altdata-enrichment","label":"Riesgo","specRef":"riesgo",
	            "sourcesConfig":[{"sourceId":"ECU-PUB-0002","version":"v1","transformers":["riesgo_kyc"]}]}]}`
	spec, err := bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(spec)
	if !strings.Contains(string(raw), `"transformers":["riesgo_kyc"]`) {
		t.Errorf("export dropped transformers: %s", raw)
	}
}
