package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

func multipartHTTPTask(ref string, parts []any) map[string]any {
	return map[string]any{
		"ref":    ref,
		"type":   "http",
		"label":  "Upload",
		"method": "POST",
		"url":    "https://ocr.example.test/upload",
		"documents": []any{
			map[string]any{"key": "cedula", "url": "{{inputs.cedula_url}}"},
			map[string]any{"key": "certificado", "documentId": "{{inputs.cert_id}}", "required": false},
		},
		"multipart": parts,
	}
}

func multipartSpec(task map[string]any) *composeSpec {
	return &composeSpec{
		Label:      "Multipart",
		Alias:      "multipart",
		Category:   "OTHER",
		ExtraNodes: startNode,
		Tasks:      []map[string]any{task},
		Edges:      []map[string]any{{"from": "start", "to": task["ref"]}},
	}
}

func validMultipartParts() []any {
	return []any{
		map[string]any{"field": "front", "document": "cedula", "fileName": "{{inputs.person_id}}.jpg", "contentType": "image/jpeg"},
		map[string]any{"field": "cert", "document": "certificado", "allFiles": true},
		map[string]any{"field": "person_id", "text": "{{inputs.person_id}}"},
	}
}

func TestRewriteRefsInTaskTemplates_MultipartTextAndFileName(t *testing.T) {
	refMap := map[string]string{"scoring": "scoring-engine-score-30402a"}
	task := multipartHTTPTask("upload", []any{
		map[string]any{"field": "front", "document": "cedula", "fileName": "{{scoring.case_id}}-{{documents.cedula.fileName}}"},
		map[string]any{"field": "score", "text": "{{task_outputs.scoring.score}}"},
		map[string]any{"field": "bare", "text": "{{scoring.band}}"},
		map[string]any{"field": "plain", "text": "{{inputs.person_id}}"},
	})
	if err := rewriteRefsInTaskTemplates(task, refMap); err != nil {
		t.Fatalf("rewriteRefsInTaskTemplates: %v", err)
	}
	parts := task["multipart"].([]any)
	want := []map[string]string{
		{"fileName": "{{task_outputs.scoring-engine-score-30402a.case_id}}-{{documents.cedula.fileName}}"},
		{"text": "{{task_outputs.scoring-engine-score-30402a.score}}"},
		{"text": "{{task_outputs.scoring-engine-score-30402a.band}}"},
		{"text": "{{inputs.person_id}}"},
	}
	for i, w := range want {
		p := parts[i].(map[string]any)
		for k, v := range w {
			if p[k] != v {
				t.Errorf("multipart[%d].%s:\n got  %q\n want %q", i, k, p[k], v)
			}
		}
	}
	// Literals stay literal: a field named after a ref is not a ref.
	if got := parts[1].(map[string]any)["field"]; got != "score" {
		t.Errorf("multipart[1].field must not be rewritten, got %q", got)
	}
	if got := parts[0].(map[string]any)["document"]; got != "cedula" {
		t.Errorf("multipart[0].document must not be rewritten, got %q", got)
	}
}

func TestRewriteRefsInTaskTemplates_MultipartUnknownHeadIsAnError(t *testing.T) {
	task := multipartHTTPTask("upload", []any{
		map[string]any{"field": "x", "text": "{{scorng.score}}"},
	})
	err := rewriteRefsInTaskTemplates(task, map[string]string{"scoring": "scoring-abc123"})
	if err == nil || !strings.Contains(err.Error(), "multipart[0].text") {
		t.Fatalf("a typo'd head in multipart text must be rejected naming the field, got: %v", err)
	}
}

func TestTemplateDependencyRefs_MultipartCounts(t *testing.T) {
	task := multipartHTTPTask("upload", []any{
		map[string]any{"field": "front", "document": "cedula", "fileName": "{{namer.file}}"},
		map[string]any{"field": "score", "text": "{{task_outputs.scoring.score}}"},
		map[string]any{"field": "plain", "text": "{{inputs.person_id}}"},
	})
	got := templateDependencyRefs(task)
	seen := map[string]bool{}
	for _, r := range got {
		seen[r] = true
	}
	for _, want := range []string{"namer", "scoring"} {
		if !seen[want] {
			t.Errorf("templateDependencyRefs must count %q from multipart, got %v", want, got)
		}
	}
	if seen["inputs"] || seen["documents"] {
		t.Errorf("reserved scopes are not dependencies, got %v", got)
	}
}

func TestTemplateDependencyRefs_MultipartLiteralIsNotARef(t *testing.T) {
	// "end.pdf" reads like a bare <ref>.<path>; counting it ordered the node after a
	// downstream "end" and apply failed with a cycle.
	task := multipartHTTPTask("upload", []any{
		map[string]any{"field": "front", "document": "cedula", "fileName": "end.pdf"},
		map[string]any{"field": "note", "text": "scoring.v1"},
	})
	for _, ref := range templateDependencyRefs(task) {
		if ref == "end" || ref == "scoring" {
			t.Errorf("literal multipart values are not dependencies, got %q", ref)
		}
	}
}

func TestTemplateDependencyRefs_NoMultipartUnchanged(t *testing.T) {
	task := map[string]any{"type": "http", "url": "https://x.test", "body": `{"a": "{{scoring.x}}"}`}
	got := templateDependencyRefs(task)
	if len(got) == 0 || got[len(got)-1] != "scoring" {
		t.Errorf("got %v, want scoring counted from body", got)
	}
}

func TestValidateNoResidualSpecRefs_MultipartLiteralsMatchingARef(t *testing.T) {
	refMap := map[string]string{"score": "score-abc123", "cedula": "cedula-def456"}
	body := map[string]any{
		"type":      "http",
		"documents": []any{map[string]any{"key": "cedula", "url": "{{inputs.u}}"}},
		"multipart": []any{
			map[string]any{"field": "score", "text": "{{inputs.s}}"},
			map[string]any{"field": "front", "document": "cedula", "contentType": "image/jpeg"},
		},
	}
	if err := validateNoResidualSpecRefs(body, refMap, "node"); err != nil {
		t.Fatalf("field/document/documents.key literals equal to a ref are not residual refs: %v", err)
	}
	// A text that IS a bare ref still trips the safety net.
	body["multipart"] = []any{map[string]any{"field": "x", "text": "score"}}
	if err := validateNoResidualSpecRefs(body, refMap, "node"); err == nil {
		t.Fatal("a multipart text equal to a spec ref must still be reported as residual")
	}
}

func TestPreflightTasks_MultipartAccepted(t *testing.T) {
	if err := preflightTasks(multipartSpec(multipartHTTPTask("upload", validMultipartParts()))); err != nil {
		t.Fatalf("preflight should accept a well-formed multipart http task, got: %v", err)
	}
}

func TestPreflightTasks_MultipartAbsentOrEmptyIsUnchanged(t *testing.T) {
	for name, mp := range map[string]any{"null": nil, "empty": []any{}} {
		task := multipartHTTPTask("upload", nil)
		task["multipart"] = mp
		task["method"] = "GET"
		task["body"] = `{"a": 1}`
		if err := preflightTasks(multipartSpec(task)); err != nil {
			t.Errorf("%s multipart must not trigger multipart checks, got: %v", name, err)
		}
	}
}

func TestPreflightTasks_MultipartRejections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(task map[string]any)
		want   string
	}{
		{"not a list", func(task map[string]any) { task["multipart"] = map[string]any{"field": "x"} }, "must be a list of parts"},
		{"part not an object", func(task map[string]any) { task["multipart"] = []any{"front"} }, "multipart[0] must be an object"},
		{"GET", func(task map[string]any) { task["method"] = "GET" }, "Use method POST, PUT or PATCH"},
		{"no method defaults to GET", func(task map[string]any) { delete(task, "method") }, "a GET request"},
		{"DELETE", func(task map[string]any) { task["method"] = "delete" }, "a DELETE request"},
		{"body and multipart", func(task map[string]any) { task["body"] = `{"a": 1}` }, "has both 'body' and 'multipart'"},
		{"both document and text", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "document": "cedula", "text": "x"}}
		}, "needs exactly one of"},
		{"neither document nor text", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f"}}
		}, "needs exactly one of"},
		{"empty field", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": " ", "text": "x"}}
		}, "multipart[0].field must be a non-empty"},
		{"quote in field", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": `a"b`, "text": "x"}}
		}, "without quotes or line breaks"},
		{"undeclared document", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "document": "pasaporte"}}
		}, `sends document "pasaporte", which is not declared`},
		{"fileName on text", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "text": "x", "fileName": "a.txt"}}
		}, "fileName only applies to a document part"},
		{"allFiles on text", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "text": "x", "allFiles": true}}
		}, "allFiles only applies to a document part"},
		{"fileName not a string", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "document": "cedula", "fileName": 5}}
		}, "fileName must be a string"},
		{"contentType not a string", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "document": "cedula", "contentType": true}}
		}, "contentType must be a string"},
		{"allFiles not a boolean", func(task map[string]any) {
			task["multipart"] = []any{map[string]any{"field": "f", "document": "cedula", "allFiles": "yes"}}
		}, "allFiles must be true or false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := multipartHTTPTask("upload", validMultipartParts())
			tc.mutate(task)
			err := preflightTasks(multipartSpec(task))
			if err == nil {
				t.Fatalf("preflight must reject: %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should contain %q, got:\n%v", tc.want, err)
			}
		})
	}
}

func TestBundleToApplySpec_MultipartRefsFollowTheSpecRef(t *testing.T) {
	bundle := strings.Replace(sampleExportBundle,
		`"endConfig": {"pdfConfig": {"enabled": true, "sourcesConfig": []}}}`,
		`"endConfig": {"pdfConfig": {"enabled": true, "sourcesConfig": []}}},
    {"alias": "upload-444444", "specRef": "upload", "workflowAlias": "scoring-pipeline",
     "type": "http", "label": "Upload", "method": "POST", "url": "https://x.test",
     "documents": [{"key": "cedula", "url": "{{inputs.u}}", "required": true}],
     "multipart": [
       {"field": "front", "document": "cedula", "fileName": "{{task_outputs.score-222222.case}}.jpg", "allFiles": true},
       {"field": "score", "text": "{{task_outputs.score-222222.total}}"}
     ]}`, 1)
	bundle = strings.Replace(bundle,
		`{"nodeId": "end-333333", "type": "end", "label": "End", "taskAlias": "end-333333"}`,
		`{"nodeId": "end-333333", "type": "end", "label": "End", "taskAlias": "end-333333"},
      {"nodeId": "upload-444444", "type": "http", "label": "Upload", "taskAlias": "upload-444444", "data": {}}`, 1)
	spec, err := bundleToApplySpec(json.RawMessage(bundle), refFromSpecRef)
	if err != nil {
		t.Fatalf("bundleToApplySpec: %v", err)
	}
	raw, _ := json.Marshal(spec)
	text := string(raw)
	for _, want := range []string{
		`"fileName":"{{task_outputs.score.case}}.jpg"`,
		`"text":"{{task_outputs.score.total}}"`,
		`"field":"front"`,
		`"document":"cedula"`,
		`"allFiles":true`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("exported spec lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "score-222222") {
		t.Errorf("exported multipart still names the server alias:\n%s", text)
	}
}
