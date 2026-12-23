package cmd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type structuredMultipartCase struct {
	name  string
	parts string // JSON of the task's multipart
	want  string // "" = accepted, else a fragment of the error
}

func parseMultipartParts(t *testing.T, raw string) []any {
	t.Helper()
	var parts []any
	if err := json.Unmarshal([]byte(raw), &parts); err != nil {
		t.Fatalf("bad fixture %s: %v", raw, err)
	}
	return parts
}

func nestedObjectPart(levels int) string {
	part := `{"field": "leaf", "text": "x"}`
	for i := 1; i < levels; i++ {
		part = `{"field": "level", "object": {"parts": [` + part + `]}}`
	}
	return "[" + part + "]"
}

var structuredMultipartCases = []structuredMultipartCase{
	{"file by url", `[{"field": "f", "file": {"url": "{{inputs.u}}"}, "fileName": "a.pdf", "contentType": "application/pdf"}]`, ""},
	{"file by stored document with filter", `[{"field": "f", "file": {"borrowerId": "{{inputs.b}}", "documentKey": "cedula", "filter": {"key": "label", "equals": "front"}, "required": false}}]`, ""},
	{"file by base64", `[{"field": "f", "file": {"base64": "{{inputs.b64}}"}}]`, ""},
	{"file with an empty source", `[{"field": "f", "file": {"documentId": ""}}]`, ""},
	{"object with dots", `[{"field": "address", "object": {"nameFormat": "dots", "parts": [{"field": "city", "text": "Quito"}]}}]`, ""},
	{"list with keys", `[{"field": "files", "list": {"items": "{{inputs.files}}", "each": [{"field": "file", "file": {"url": "{{item.url}}"}}, {"field": "description", "text": "{{item.label}}"}]}}]`, ""},
	{"list of plain values", `[{"field": "files", "list": {"items": "{{inputs.urls}}", "nameFormat": "emptyBrackets", "eachValue": {"file": {"url": "{{item}}"}}}}]`, ""},
	{"list over a stored document", `[{"field": "files", "list": {"document": {"documentId": "{{inputs.d}}"}, "nameFormat": "repeat", "required": false, "eachValue": {"file": {"currentFile": true}, "fileName": "{{item.label}}"}}}]`, ""},
	{"currentFile inside an object of the list", `[{"field": "files", "list": {"document": {"documentId": "d"}, "each": [{"field": "o", "object": {"parts": [{"field": "f", "file": {"currentFile": true}}]}}]}}]`, ""},
	{"declared document in a nested part", `[{"field": "o", "object": {"parts": [{"field": "f", "document": "cedula", "allFiles": true}]}}]`, ""},
	{"five levels", nestedObjectPart(5), ""},

	{"six levels", nestedObjectPart(6), "at most 5 levels"},
	{"two values", `[{"field": "f", "text": "x", "file": {"url": "https://x.test"}}]`, "needs exactly one of"},
	{"no file source", `[{"field": "f", "file": {}}]`, "exactly one source"},
	{"two file sources", `[{"field": "f", "file": {"url": "https://x.test", "base64": "eA=="}}]`, "exactly one source"},
	{"half a borrower source", `[{"field": "f", "file": {"borrowerId": "b"}}]`, "must be set together"},
	{"filter on a url", `[{"field": "f", "file": {"url": "https://x.test", "filter": {"key": "label", "equals": "a"}}}]`, "filter only applies to a stored document"},
	{"filter without key", `[{"field": "f", "file": {"documentId": "d", "filter": {"key": " ", "equals": "a"}}}]`, "filter needs a key"},
	{"allFiles on a file", `[{"field": "f", "file": {"url": "https://x.test"}, "allFiles": true}]`, "to send several files use a list"},
	{"fileName on an object", `[{"field": "f", "fileName": "a", "object": {"parts": [{"field": "a", "text": "x"}]}}]`, "fileName only applies"},
	{"currentFile outside a list", `[{"field": "f", "file": {"currentFile": true}}]`, "currentFile only works"},
	{"currentFile in a list of items", `[{"field": "f", "list": {"items": "{{inputs.x}}", "eachValue": {"file": {"currentFile": true}}}}]`, "currentFile only works"},
	{"currentFile in an items list nested in a document list", `[{"field": "f", "list": {"document": {"documentId": "d"}, "each": [{"field": "in", "list": {"items": "{{item.metadata}}", "eachValue": {"file": {"currentFile": true}}}}]}}]`, "currentFile only works"},
	{"object without parts", `[{"field": "f", "object": {"parts": []}}]`, "at least one part"},
	{"object with a list format", `[{"field": "f", "object": {"nameFormat": "repeat", "parts": [{"field": "a", "text": "x"}]}}]`, "object.nameFormat must be one of"},
	{"nested part without field", `[{"field": "f", "object": {"parts": [{"text": "x"}]}}]`, "multipart[0].object.parts[0].field"},
	{"nested undeclared document", `[{"field": "f", "object": {"parts": [{"field": "a", "document": "pasaporte"}]}}]`, "is not declared"},
	{"list without a source", `[{"field": "f", "list": {"eachValue": {"text": "x"}}}]`, "exactly one of 'items'"},
	{"list with two sources", `[{"field": "f", "list": {"items": "{{inputs.x}}", "document": {"documentId": "d"}, "eachValue": {"text": "x"}}}]`, "exactly one of 'items'"},
	{"list document with two sources", `[{"field": "f", "list": {"document": {"documentId": "d", "borrowerId": "b", "documentKey": "k"}, "eachValue": {"text": "x"}}}]`, "list.document needs exactly one"},
	{"list without elements", `[{"field": "f", "list": {"items": "{{inputs.x}}"}}]`, "exactly one of 'each'"},
	{"list with each and eachValue", `[{"field": "f", "list": {"items": "{{inputs.x}}", "each": [{"field": "a", "text": "x"}], "eachValue": {"text": "x"}}}]`, "exactly one of 'each'"},
	{"repeat with keys", `[{"field": "f", "list": {"items": "{{inputs.x}}", "nameFormat": "repeat", "each": [{"field": "a", "text": "x"}]}}]`, "only names plain values"},
	{"emptyBrackets with an object value", `[{"field": "f", "list": {"items": "{{inputs.x}}", "nameFormat": "emptyBrackets", "eachValue": {"object": {"parts": [{"field": "a", "text": "x"}]}}}}]`, "only names plain values"},
	{"unknown list format", `[{"field": "f", "list": {"items": "{{inputs.x}}", "nameFormat": "commas", "eachValue": {"text": "x"}}}]`, "list.nameFormat must be one of"},
}

func TestPreflightTasks_StructuredMultipart(t *testing.T) {
	for _, tc := range structuredMultipartCases {
		t.Run(tc.name, func(t *testing.T) {
			err := preflightTasks(multipartSpec(multipartHTTPTask("upload", parseMultipartParts(t, tc.parts))))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("preflight should accept it, got: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error should contain %q, got: %v", tc.want, err)
			}
		})
	}
}

func TestPreflightTasks_DocumentFilter(t *testing.T) {
	cases := []struct {
		name     string
		document string
		want     string
	}{
		{"stored document", `{"key": "a", "documentId": "d", "filter": {"key": "metadata.side", "equals": "front"}}`, ""},
		{"null filter on a url", `{"key": "a", "url": "https://x.test", "filter": null}`, ""},
		{"url", `{"key": "a", "url": "https://x.test", "filter": {"key": "label", "equals": "x"}}`, "not to a url"},
		{"no key", `{"key": "a", "documentId": "d", "filter": {"equals": "x"}}`, "filter needs a key"},
		{"not an object", `{"key": "a", "documentId": "d", "filter": "front"}`, "filter must be an object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var document map[string]any
			if err := json.Unmarshal([]byte(tc.document), &document); err != nil {
				t.Fatal(err)
			}
			task := multipartHTTPTask("upload", nil)
			delete(task, "multipart")
			task["body"] = `{"f": "{{documents.a.base64}}"}`
			task["documents"] = []any{document}
			err := preflightTasks(multipartSpec(task))
			if tc.want == "" && err != nil {
				t.Fatalf("preflight should accept it, got: %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error should contain %q, got: %v", tc.want, err)
			}
		})
	}
}

// Every template surface of the tree: none may keep the spec ref, bare or prefixed.
func TestRewriteRefsInTaskTemplates_StructuredMultipartAndDocuments(t *testing.T) {
	const alias = "fetch-abc123"
	surfaces := `[
	  {"field": "a", "file": {"url": "{{REF.v}}"}, "fileName": "{{REF.v}}.pdf"},
	  {"field": "b", "file": {"documentId": "{{REF.v}}", "filter": {"key": "label", "equals": "{{REF.v}}"}}},
	  {"field": "c", "file": {"borrowerId": "{{REF.v}}", "documentKey": "{{REF.v}}"}},
	  {"field": "d", "file": {"base64": "{{REF.v}}"}},
	  {"field": "e", "object": {"parts": [{"field": "x", "text": "{{REF.v}}-{{inputs.y}}"}]}},
	  {"field": "f", "list": {"items": "{{REF.v}}", "each": [{"field": "x", "text": "{{item.a}} {{REF.v}}"}]}},
	  {"field": "g", "list": {"document": {"borrowerId": "{{REF.v}}", "documentKey": "{{REF.v}}"}, "eachValue": {"file": {"currentFile": true}, "fileName": "{{REF.v}}"}}}
	]`
	documents := `[{"key": "one", "documentId": "{{REF.v}}", "filter": {"key": "label", "equals": "{{REF.v}}"}},
	  {"key": "two", "borrowerId": "{{REF.v}}", "documentKey": "{{REF.v}}"}, {"key": "three", "url": "{{REF.v}}"}]`
	for _, form := range []string{"fetch", "task_outputs.fetch"} {
		t.Run(form, func(t *testing.T) {
			task := multipartHTTPTask("upload", parseMultipartParts(t, strings.ReplaceAll(surfaces, "REF", form)))
			task["documents"] = parseMultipartParts(t, strings.ReplaceAll(documents, "REF", form))
			delete(task, "url") // a literal url counts as a head of its own; only the parts matter here
			if got := templateDependencyRefs(task); !reflect.DeepEqual(got, []string{"fetch"}) {
				t.Errorf("dependencies = %v, want [fetch]", got)
			}
			if err := rewriteRefsInTaskTemplates(task, map[string]string{"fetch": alias}); err != nil {
				t.Fatal(err)
			}
			want := parseMultipartParts(t, strings.ReplaceAll(surfaces, "REF", "task_outputs."+alias))
			if !reflect.DeepEqual(task["multipart"], want) {
				got, _ := json.MarshalIndent(task["multipart"], "", " ")
				t.Errorf("multipart not fully rewritten:\n%s", got)
			}
			wantDocuments := parseMultipartParts(t, strings.ReplaceAll(documents, "REF", "task_outputs."+alias))
			if !reflect.DeepEqual(task["documents"], wantDocuments) {
				t.Errorf("documents not fully rewritten: %v", task["documents"])
			}
		})
	}
}

// {{item...}} is the list's element inside each / eachValue, and a plain ref elsewhere,
// even when a node's ref and an inputMapping are called "item".
func TestRewriteRefsInTaskTemplates_ListItemIsNotTheNodeCalledItem(t *testing.T) {
	const inside = `[{"field": "x", "text": "{{item}} {{item.url}} {{item[0].url}} {{ item.kind }}"},
	  {"field": "inner", "list": {"items": "{{item.files}}", "eachValue": {"text": "{{item.id}}"}}}]`
	task := multipartHTTPTask("upload", parseMultipartParts(t, `[
	  {"field": "outside", "text": "{{item.url}}"},
	  {"field": "files", "list": {"items": "{{item.files}}", "each": `+inside+`}}]`))
	task["inputMappings"] = map[string]any{"item": "inputs.other"}
	if err := rewriteRefsInTaskTemplates(task, map[string]string{"item": "item-abc123"}); err != nil {
		t.Fatal(err)
	}
	parts := task["multipart"].([]any)
	if got := asMap(parts[0])["text"]; got != "{{task_outputs.item-abc123.url}}" {
		t.Errorf("outside a list item is the node, got %q", got)
	}
	list := asMap(asMap(parts[1])["list"])
	if got := list["items"]; got != "{{task_outputs.item-abc123.files}}" {
		t.Errorf("list.items is outside its own elements, got %q", got)
	}
	if want := parseMultipartParts(t, inside); !reflect.DeepEqual(list["each"], want) {
		t.Errorf("each must keep {{item...}}:\n got  %v\n want %v", list["each"], want)
	}

	onlyInside := multipartHTTPTask("upload", parseMultipartParts(t,
		`[{"field": "f", "list": {"items": "{{inputs.files}}", "each": `+inside+`}}]`))
	delete(onlyInside, "url")
	if got := templateDependencyRefs(onlyInside); len(got) != 0 {
		t.Errorf("{{item...}} inside a list is not a dependency, got %v", got)
	}
}

func TestRewriteRefsInTaskTemplates_NestedUnknownHeadNamesThePath(t *testing.T) {
	task := multipartHTTPTask("upload", parseMultipartParts(t,
		`[{"field": "f", "list": {"items": "{{inputs.x}}", "each": [{"field": "a", "text": "{{ftch.v}}"}]}}]`))
	err := rewriteRefsInTaskTemplates(task, map[string]string{"fetch": "fetch-abc123"})
	if err == nil || !strings.Contains(err.Error(), "multipart[0].list.each[0].text") {
		t.Fatalf("a typo'd head must be rejected naming the nested field, got: %v", err)
	}
}

func TestValidateNoResidualSpecRefs_StructuredLiteralsMatchingARef(t *testing.T) {
	refMap := map[string]string{}
	for _, ref := range []string{"score", "cedula", "repeat", "dots", "label", "front"} {
		refMap[ref] = ref + "-abc123"
	}
	body := map[string]any{
		"type":      "http",
		"documents": parseMultipartParts(t, `[{"key": "cedula", "borrowerId": "{{inputs.b}}", "documentKey": "cedula", "filter": {"key": "label", "equals": "front"}}]`),
		"multipart": parseMultipartParts(t, `[
		  {"field": "o", "object": {"nameFormat": "dots", "parts": [{"field": "score", "document": "cedula"}]}},
		  {"field": "l", "list": {"document": {"borrowerId": "{{inputs.b}}", "documentKey": "cedula"}, "nameFormat": "repeat", "eachValue": {"document": "cedula"}}},
		  {"field": "f", "file": {"borrowerId": "{{inputs.b}}", "documentKey": "cedula", "filter": {"key": "label", "equals": "front"}}}]`),
	}
	if err := validateNoResidualSpecRefs(body, refMap, "node"); err != nil {
		t.Fatalf("literals equal to a ref are not residual refs: %v", err)
	}
	body["multipart"] = parseMultipartParts(t, `[{"field": "o", "object": {"parts": [{"field": "x", "text": "score"}]}}]`)
	if err := validateNoResidualSpecRefs(body, refMap, "node"); err == nil {
		t.Fatal("a nested text equal to a spec ref must still be reported as residual")
	}
}

// The server's apply re-points only the prefixed task_outputs.<ref> form, so a bare
// {{ref.field}} in url/body/headers or the end node's outputJson used to reach the runtime
// still naming the spec-local ref and resolve to nothing.
func TestRewriteRefsInTaskTemplates_BareRefsBecomePrefixedOutsideMultipart(t *testing.T) {
	refMap := map[string]string{"primero": "primero", "score": "score"}
	http := map[string]any{
		"type":    "http",
		"url":     "https://api.test/{{primero.id}}?q={{inputs.q}}",
		"body":    `{"a": "{{primero.status_code}}", "b": {{task_outputs.score.total}}, "c": "{{documents.k.base64}}", "d": "{{token}}", "e": "{{self.x}}"}`,
		"headers": `{"X-Id": "{{primero.id}}"}`,
	}
	if err := rewriteRefsInTaskTemplates(http, refMap); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{
		"url":     "https://api.test/{{task_outputs.primero.id}}?q={{inputs.q}}",
		"body":    `{"a": "{{task_outputs.primero.status_code}}", "b": {{task_outputs.score.total}}, "c": "{{documents.k.base64}}", "d": "{{token}}", "e": "{{self.x}}"}`,
		"headers": `{"X-Id": "{{task_outputs.primero.id}}"}`,
	} {
		if http[field] != want {
			t.Errorf("%s:\n got  %s\n want %s", field, http[field], want)
		}
	}

	end := map[string]any{"type": "end", "endConfig": map[string]any{
		"outputJson": `{"s": "{{score.band}}", "pdf": "{{self.pdf_url}}", "x": "{{task_outputs.primero.id}}"}`,
	}}
	if err := rewriteRefsInTaskTemplates(end, refMap); err != nil {
		t.Fatal(err)
	}
	want := `{"s": "{{task_outputs.score.band}}", "pdf": "{{self.pdf_url}}", "x": "{{task_outputs.primero.id}}"}`
	if got := end["endConfig"].(map[string]any)["outputJson"]; got != want {
		t.Errorf("outputJson:\n got  %s\n want %s", got, want)
	}
}

// A server alias (an exported workflow re-applied) gets the same, equivalent spelling.
func TestPrefixBareTaskRefs_ServerAliasAndReservedScopes(t *testing.T) {
	in := "{{score-a1b2c3.total}} {{score-a1b2c3.items[0].a}} {{ a.b | upper }} {{inputs.x}} {{custom.y}} {{system.z}} {{entity.e:h}} {{task_outputs_by_type.http.x}} {{token}}"
	want := "{{task_outputs.score-a1b2c3.total}} {{task_outputs.score-a1b2c3.items[0].a}} {{ a.b | upper }} {{inputs.x}} {{custom.y}} {{system.z}} {{entity.e:h}} {{task_outputs_by_type.http.x}} {{token}}"
	if got := prefixBareTaskRefs(in); got != want {
		t.Errorf("\n got  %s\n want %s", got, want)
	}
}
