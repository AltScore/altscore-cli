package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// "Unificar todo en un solo PDF": the end node's attachment ids, pdfConfig.mergeAttachments /
// separate and the attachment / subflowAttachments / separateFilesList sections are backend
// fields the CLI never types. Every path that carries an endConfig must keep them verbatim
// and in order -- a dropped `separate` or a reordered section changes the client's PDF.

// The spec's worked example, fake data only.
const mergeAttachmentsEndConfig = `{
  "attachments": [
    {"id": "certificado", "type": "url", "label": "Supercias · Certificado de cumplimiento",
     "url": "{{task_outputs.consulta-supercias.certificado.url}}", "fileExtension": "pdf"},
    {"id": "captura_1", "type": "url", "label": "Captura 1", "url": "{{inputs.captura_1}}"},
    {"id": "captura_2", "type": "url", "label": "Captura 2", "url": "{{inputs.captura_2}}"}
  ],
  "includeSubflowAttachments": true,
  "pdfConfig": {
    "enabled": true,
    "mergeAttachments": true,
    "sourcesConfig": [
      {"type": "reportHeader"},
      {"type": "http", "taskAlias": "consulta-supercias"},
      {"type": "attachment", "id": "6f1c0d1e-0000-4000-8000-000000000001", "ref": "certificado"},
      {"type": "http", "taskAlias": "consulta-sri"},
      {"type": "attachment", "ref": "captura_1", "title": "Evidencias del proveedor", "onMissing": "skip",
       "imageLayout": "two", "page_break": false, "enabled": true},
      {"type": "attachment", "ref": "captura_2", "onMissing": "skip"},
      {"type": "subflowAttachments", "ref": "subflows", "title": "Accionistas", "onMissing": "note",
       "workflowAliases": ["kyc-accionista"], "subtitlePerChild": true, "imageLayout": "one"},
      {"type": "separateFilesList"}
    ],
    "separate": [{"ref": "node:planilla-resumen"}, {"ref": "otro_adjunto", "listInReport": false}]
  }
}`

func mergeAttachmentsSpec(t *testing.T) *composeSpec {
	t.Helper()
	var endConfig map[string]any
	if err := json.Unmarshal([]byte(mergeAttachmentsEndConfig), &endConfig); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return &composeSpec{
		Alias:    "validaciones-proveedores",
		Label:    "Validaciones Proveedores",
		Category: "EVALUATION",
		InputVariables: map[string]any{
			"ruc":       map[string]any{"type": "string"},
			"captura_1": map[string]any{"type": "string", "format": "file-ref", "accept": []any{".png", ".jpg"}},
			"captura_2": map[string]any{"type": "string", "format": "file-ref", "accept": []any{".png", ".jpg"}},
		},
		ExtraNodes: []map[string]any{{"ref": "start", "type": "start", "label": "Start"}},
		Tasks: []map[string]any{
			{"ref": "consulta-supercias", "type": "http", "label": "Supercias", "url": "https://example.test/sc/{{inputs.ruc}}", "method": "GET",
				"inputMappings": map[string]any{"ruc": "inputs.ruc"}},
			{"ref": "consulta-sri", "type": "http", "label": "SRI", "url": "https://example.test/sri/{{inputs.ruc}}", "method": "GET",
				"inputMappings": map[string]any{"ruc": "inputs.ruc"}},
			{"ref": "end", "type": "end", "label": "End", "endConfig": endConfig},
		},
		Edges: []map[string]any{
			{"from": "start", "to": "consulta-supercias"},
			{"from": "consulta-supercias", "to": "consulta-sri"},
			{"from": "consulta-sri", "to": "end"},
		},
	}
}

func wantMergeEndConfig(t *testing.T) map[string]any {
	t.Helper()
	var want map[string]any
	if err := json.Unmarshal([]byte(mergeAttachmentsEndConfig), &want); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return want
}

// Compares through JSON so []any vs []map[string]any never decides the outcome.
func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	ja, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	jb, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var va, vb any
	_ = json.Unmarshal(ja, &va)
	_ = json.Unmarshal(jb, &vb)
	return reflect.DeepEqual(va, vb)
}

func assertMergeFieldsCarried(t *testing.T, got map[string]any) {
	t.Helper()
	want := wantMergeEndConfig(t)
	if !sameJSON(t, got["attachments"], want["attachments"]) {
		t.Errorf("attachments changed:\n got %v\nwant %v", got["attachments"], want["attachments"])
	}
	if got["includeSubflowAttachments"] != true {
		t.Errorf("includeSubflowAttachments dropped: %v", got)
	}
	pdf := asMap(got["pdfConfig"])
	wantPdf := asMap(want["pdfConfig"])
	if pdf["mergeAttachments"] != true {
		t.Errorf("pdfConfig.mergeAttachments dropped: %v", pdf)
	}
	if !sameJSON(t, pdf["separate"], wantPdf["separate"]) {
		t.Errorf("pdfConfig.separate changed:\n got %v\nwant %v", pdf["separate"], wantPdf["separate"])
	}
	// Order is the report's page order: compare the whole list, not a set.
	if !sameJSON(t, pdf["sourcesConfig"], wantPdf["sourcesConfig"]) {
		t.Errorf("pdfConfig.sourcesConfig changed or reordered:\n got %v\nwant %v", pdf["sourcesConfig"], wantPdf["sourcesConfig"])
	}
}

func TestApplyCarriesMergeAttachmentFieldsToTheServer(t *testing.T) {
	capture := newComposeCapture()
	wf, err := composeWorkflowBody(nil, mergeAttachmentsSpec(t), true, false, true, false, true, true, capture)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	flat, err := buildFlatSpecForServer(wf, capture, "validaciones-proveedores")
	if err != nil {
		t.Fatalf("buildFlatSpecForServer: %v", err)
	}
	for _, n := range flat["nodes"].([]map[string]any) {
		if n["ref"] == "end" {
			assertMergeFieldsCarried(t, asMap(n["endConfig"]))
			return
		}
	}
	t.Fatal("no end node in the flat spec")
}

// A real apply posts once to /v2/workflows/apply; the body on the wire is what counts.
func TestApplyViaServerPostsMergeAttachmentFieldsVerbatim(t *testing.T) {
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&posted)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"create","workflowAlias":"validaciones-proveedores","dryRun":true,
			"validation":{"valid":true,"findings":[],"skippedNodeIds":[]},"workflow":{"nodes":[],"edges":[]},"tasks":[]}`))
	}))
	defer srv.Close()

	capture := newComposeCapture()
	wf, err := composeWorkflowBody(nil, mergeAttachmentsSpec(t), true, false, true, false, true, true, capture)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	flat, err := buildFlatSpecForServer(wf, capture, "validaciones-proveedores")
	if err != nil {
		t.Fatalf("buildFlatSpecForServer: %v", err)
	}
	cmd, _, _ := serverApplyTestCmd()
	if _, err := applyViaServer(newTestClient(t, srv.URL), cmd, flat, serverApplyOptions{DryRun: true}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	spec := asMap(posted["spec"])
	if spec == nil {
		spec = posted
	}
	for _, n := range asSlice(spec["nodes"]) {
		if nm := asMap(n); nm["ref"] == "end" {
			assertMergeFieldsCarried(t, asMap(nm["endConfig"]))
			return
		}
	}
	t.Fatalf("no end node posted: %v", posted)
}

// get -> export -> apply: the export flattener must hand the fields back untouched, and
// re-point node:<alias> refs to the spec ref like it does taskAlias.
func TestExportApplySpecKeepsMergeAttachmentFields(t *testing.T) {
	endTask := map[string]any{"alias": "end-x1", "type": "end", "label": "End", "specRef": "end",
		"endConfig": wantMergeEndConfig(t)}
	bundle := map[string]any{
		"sourceAlias": "validaciones-proveedores",
		"workflow": map[string]any{
			"label": "Validaciones Proveedores",
			"nodes": []any{
				map[string]any{"nodeId": "planilla-resumen-a1", "type": "spreadsheet-builder", "label": "Planilla", "taskAlias": "planilla-resumen-a1"},
				map[string]any{"nodeId": "end-x1", "type": "end", "label": "End", "taskAlias": "end-x1"},
			},
			"edges": []any{map[string]any{"sourceNodeId": "planilla-resumen-a1", "targetNodeId": "end-x1"}},
		},
		"tasks": []any{
			map[string]any{"alias": "planilla-resumen-a1", "type": "spreadsheet-builder", "label": "Planilla", "specRef": "planilla-resumen"},
			endTask,
		},
	}
	// The live end task refers to the planilla by its server alias.
	pdf := asMap(endTask["endConfig"].(map[string]any)["pdfConfig"])
	asMap(asSlice(pdf["separate"])[0])["ref"] = "node:planilla-resumen-a1"
	raw, _ := json.Marshal(bundle)

	spec, err := bundleToApplySpec(raw, refFromSpecRef)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	for _, n := range spec["nodes"].([]map[string]any) {
		if n["ref"] == "end" {
			assertMergeFieldsCarried(t, asMap(n["endConfig"]))
			return
		}
	}
	t.Fatalf("no end node exported: %v", spec["nodes"])
}

// An attachment section or separate[] entry names a node as node:<alias>; the export
// re-points it to the spec ref, like taskAlias, and leaves an End attachment id alone.
func TestExportRepointsNodeAttachmentRefs(t *testing.T) {
	body := map[string]any{"endConfig": map[string]any{"pdfConfig": map[string]any{
		"sourcesConfig": []any{map[string]any{"type": "attachment", "ref": "node:a1"}},
		"separate":      []any{map[string]any{"ref": "node:a1"}, map[string]any{"ref": "a1"}}}}}
	rewriteAliasRefsForExport(body, map[string]string{"a1": "planilla"})
	pdf := asMap(asMap(body["endConfig"])["pdfConfig"])
	if got := asMap(asSlice(pdf["sourcesConfig"])[0])["ref"]; got != "node:planilla" {
		t.Errorf("section ref: %v", got)
	}
	if got := asMap(asSlice(pdf["separate"])[0])["ref"]; got != "node:planilla" {
		t.Errorf("separate ref: %v", got)
	}
	// A bare ref is an END attachment id, never a node: it must not be touched.
	if got := asMap(asSlice(pdf["separate"])[1])["ref"]; got != "a1" {
		t.Errorf("attachment-id ref rewritten: %v", got)
	}
}

// The oracle's new codes are printed as-is, by apply's pre-write rejection and by lint.
func TestMergeAttachmentFindingsPrintAsIs(t *testing.T) {
	findings := `[
		{"code":"PDF_ATTACHMENT_UNDECIDED","severity":"error","nodeId":"end-x1","edgeId":null,"params":{"ref":"node:planilla-resumen"},"message":"decide where the Planilla goes"},
		{"code":"PDF_MERGE_REQUIRES_PDF","severity":"error","nodeId":"end-x1","edgeId":null,"params":{},"message":"pdf off"},
		{"code":"PDF_ATTACHMENT_TYPE_UNKNOWN","severity":"warning","nodeId":"end-x1","edgeId":null,"params":{"ref":"certificado"},"message":"type unknown"},
		{"code":"PDF_MERGE_EMAIL_SIZE","severity":"warning","nodeId":"end-x1","edgeId":null,"params":{},"message":"may pass 20 MB"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"code":"UnprocessableEntity","message":"rejected","details":{"errorSubCode":"APPLY_VALIDATION_FAILED",
			"validation":{"valid":false,"skippedNodeIds":[],"refs":{"end-x1":"end"},"findings":` + findings + `}}}`))
	}))
	defer srv.Close()

	cmd, _, errb := serverApplyTestCmd()
	_, err := applyViaServer(newTestClient(t, srv.URL), cmd, map[string]any{"alias": "a"}, serverApplyOptions{})
	if err == nil || !strings.Contains(err.Error(), "2 error(s)") {
		t.Fatalf("expected the two errors to fail the apply, got %v", err)
	}
	for _, want := range []string{
		`[ERROR] PDF_ATTACHMENT_UNDECIDED (node "end"): decide where the Planilla goes`,
		"[ERROR] PDF_MERGE_REQUIRES_PDF",
		"[WARN] PDF_ATTACHMENT_TYPE_UNKNOWN",
		"[WARN] PDF_MERGE_EMAIL_SIZE",
	} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr missing %q; got:\n%s", want, errb.String())
		}
	}

	var parsed []validationFinding
	if err := json.Unmarshal([]byte(findings), &parsed); err != nil {
		t.Fatal(err)
	}
	report := lintReport{Issues: []lintIssue{}}
	mergeServerFindings(&report, parsed)
	if len(report.Issues) != 4 {
		t.Fatalf("lint issues: %+v", report.Issues)
	}
	if report.Issues[0].Code != "PDF_ATTACHMENT_UNDECIDED" || report.Issues[0].Severity != "error" || report.Issues[0].Source != "server" {
		t.Errorf("first issue: %+v", report.Issues[0])
	}
	if report.Issues[2].Code != "PDF_ATTACHMENT_TYPE_UNKNOWN" || report.Issues[2].Severity != "warning" {
		t.Errorf("third issue: %+v", report.Issues[2])
	}
}

// Attachment sections take their title from the file's label, so lint must not ask for one.
func TestReadabilityDoesNotAskTitlesOfAttachmentSections(t *testing.T) {
	endTasks := []map[string]any{{"endConfig": wantMergeEndConfig(t)}}
	var errb bytes.Buffer
	adviseHandoffReadability(map[string]any{}, endTasks, nil, &errb)
	out := errb.String()
	for _, ref := range []string{"attachment[", "subflowAttachments[", "separateFilesList["} {
		if strings.Contains(out, ref) {
			t.Errorf("untitled advisory names an attachment section %q:\n%s", ref, out)
		}
	}
}

// ----- attachment-slots -----

const slotsResponse = `{"slots":[
 {"ref":"certificado","kind":"endAttachment","label":"Supercias · Certificado de cumplimiento","fileType":"unknown","insertable":"unknown","cardinality":"one","origin":{"path":"consulta-supercias.certificado.url"}},
 {"ref":"node:planilla-resumen","kind":"spreadsheet","label":"Planilla de validaciones","fileType":"other","insertable":"no","cardinality":"one","origin":{"nodeAlias":"planilla-resumen"}},
 {"ref":"subflows","kind":"subflows","label":"Archivos de subflujos","fileType":"unknown","insertable":"unknown","cardinality":"many","origin":{},"extra":"kept"}]}`

func slotsWorkflow(ends ...string) map[string]any {
	nodes := []any{map[string]any{"nodeId": "start", "type": "start"}}
	for _, e := range ends {
		nodes = append(nodes, map[string]any{"nodeId": e, "type": "end", "taskAlias": e})
	}
	return map[string]any{"id": "wf-1", "alias": "validaciones-proveedores", "nodes": nodes, "edges": []any{}}
}

func TestAttachmentSlots_PostsTheValidateBodyPlusEndAndPrintsATable(t *testing.T) {
	srv, seen := ppServer(t, map[string]func(http.ResponseWriter){
		"POST /v2/workflows/attachment-slots": ppJSON(200, slotsResponse),
	})
	var out, errb bytes.Buffer
	if err := runAttachmentSlots(newTestClient(t, srv.URL), &out, &errb, slotsWorkflow("end"), "", false); err != nil {
		t.Fatalf("run: %v", err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte((*seen)[0].Body), &sent); err != nil {
		t.Fatalf("body: %v", err)
	}
	if sent["endNodeId"] != "end" || asMap(sent["workflow"])["alias"] != "validaciones-proveedores" {
		t.Errorf("request body: %v", sent)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("want header + 3 rows, got:\n%s", out.String())
	}
	for _, col := range []string{"REF", "KIND", "LABEL", "TYPE", "INSERTABLE", "CARDINALITY"} {
		if !strings.Contains(lines[0], col) {
			t.Errorf("header lacks %s: %q", col, lines[0])
		}
	}
	if f := strings.Fields(lines[2]); f[0] != "node:planilla-resumen" || f[1] != "spreadsheet" || f[len(f)-2] != "no" || f[len(f)-1] != "one" {
		t.Errorf("planilla row: %q", lines[2])
	}
}

func TestAttachmentSlots_JSONIsTheServerResponse(t *testing.T) {
	srv, _ := ppServer(t, map[string]func(http.ResponseWriter){
		"POST /v2/workflows/attachment-slots": ppJSON(200, slotsResponse),
	})
	var out bytes.Buffer
	if err := runAttachmentSlots(newTestClient(t, srv.URL), &out, &bytes.Buffer{}, slotsWorkflow("end"), "", true); err != nil {
		t.Fatalf("run: %v", err)
	}
	var got, want any
	_ = json.Unmarshal(out.Bytes(), &got)
	_ = json.Unmarshal([]byte(slotsResponse), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("--json must print the response as-is:\n%s", out.String())
	}
}

func TestAttachmentSlots_EndNodeChoice(t *testing.T) {
	if _, err := pickEndNodeID(slotsWorkflow("end-a", "end-b"), ""); err == nil ||
		!strings.Contains(err.Error(), "--end") || !strings.Contains(err.Error(), "end-a, end-b") {
		t.Errorf("two ends without --end: %v", err)
	}
	if id, err := pickEndNodeID(slotsWorkflow("end-a", "end-b"), "end-b"); err != nil || id != "end-b" {
		t.Errorf("--end end-b: %q %v", id, err)
	}
	if _, err := pickEndNodeID(slotsWorkflow("end-a"), "start"); err == nil || !strings.Contains(err.Error(), "not an end node") {
		t.Errorf("--end on a non-end node: %v", err)
	}
	if _, err := pickEndNodeID(slotsWorkflow(), ""); err == nil || !strings.Contains(err.Error(), "no end node") {
		t.Errorf("no end node: %v", err)
	}
}

func TestAttachmentSlots_OlderBackendIsAClearError(t *testing.T) {
	srv, _ := ppServer(t, nil)
	err := runAttachmentSlots(newTestClient(t, srv.URL), &bytes.Buffer{}, &bytes.Buffer{}, slotsWorkflow("end"), "", false)
	if err == nil || !strings.Contains(err.Error(), "not deployed there yet") {
		t.Fatalf("got: %v", err)
	}
}

func TestAttachmentSlots_IsRegistered(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"workflows-v2", "attachment-slots"})
	if err != nil || cmd.Name() != "attachment-slots" {
		t.Fatalf("not registered: %v", err)
	}
	for _, flag := range []string{"end", "json"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("lacks --%s", flag)
		}
	}
}
