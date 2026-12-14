package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Fictitious fixtures only: ids, sources and values are made up.

const failuresOutputFixture = `{
  "id": "exec-parent",
  "isSuccess": false,
  "notices": [
    {"message": "[DEMO-CREATE-CLIENT - v1] HTTP 400 - seller not found", "severity": "error",
     "sourceId": "DEMO-CREATE-CLIENT", "sourceVersion": "v1",
     "details": {"statusCode": 400, "body": {"error": {"code": "E-12", "message": "seller 17.0 not found"}}}},
    {"message": "[XYZ-PUB-0001 - v2] HTTP 503", "severity": "error"},
    {"message": "[XYZ-PUB-0002 - v1] Could not reach the registry (subflow kyc-person, item 4) (subflow kyb)",
     "severity": "error", "sourceId": "XYZ-PUB-0002", "sourceVersion": "v1",
     "trail": [{"workflowAlias": "kyc-person", "executionId": "exec-child", "item": 4},
               {"workflowAlias": "kyb", "executionId": "exec-mid"}]},
    {"message": "Score below the threshold", "severity": "error"},
    {"message": "[XYZ-PUB-0003 - v1] slow answer", "severity": "warning", "sourceId": "XYZ-PUB-0003"}
  ]
}`

const parentTaskExecutionsFixture = `[
  {"taskAlias": "create-client-1a2b3c", "taskType": "altdata-enrichment", "workflowAttempt": 1,
   "input": {"seller_id": 17.0, "group_id": 12},
   "output": {"sources_output_packages": {
     "DEMO-CREATE-CLIENT": {"sourceId": "DEMO-CREATE-CLIENT", "version": "v1", "isSuccess": false,
       "errorMessage": "HTTP 400 - seller not found",
       "inputs": {"seller_id": 17.0, "group_id": 12, "_task_outputs": {"x": 1}}}}}},
  {"taskAlias": "registry-9f8e7d", "taskType": "altdata-enrichment", "workflowAttempt": 1,
   "input": {"taxId": "0000000000001"},
   "output": {"sources_output_packages": {
     "XYZ-PUB-0001": {"sourceId": "XYZ-PUB-0001", "version": "v2", "isSuccess": false,
       "errorMessage": "HTTP 503", "inputs": {"taxId": "0000000000001", "tenant": "demo"}}}}}
]`

const childStateFixture = `{"state": {"data_flow": {"task_outputs": {
  "registry-check-4d5e6f": {"sources_output_packages": {
    "XYZ-PUB-0002": {"sourceId": "XYZ-PUB-0002", "version": "v1", "isSuccess": false,
      "errorMessage": "Could not reach the registry", "inputs": {"personId": "0000000001"}}}}}}}}`

type fakeFailuresBackend struct {
	*httptest.Server
	calls []string
}

func newFakeFailuresBackend(t *testing.T, routes map[string]string) *fakeFailuresBackend {
	t.Helper()
	f := &fakeFailuresBackend{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path
		if run := r.URL.Query().Get("workflow-execution-id"); run != "" {
			key += "?" + run
		}
		f.calls = append(f.calls, key)
		body, ok := routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"NotFoundError","message":"no results found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.Server.Close)
	return f
}

func runFailures(t *testing.T, f *fakeFailuresBackend, id string) (executionFailures, string) {
	t.Helper()
	routeLoadClientTo(t, f.URL)
	cmd := makeExFailuresCmd()
	cmd.SetArgs([]string{id})
	var stderr strings.Builder
	cmd.SetErr(&stderr)
	out := captureStdoutOf(t, cmd.Execute)
	if out.err != nil {
		t.Fatalf("command failed: %v", out.err)
	}
	var got executionFailures
	if err := json.Unmarshal([]byte(out.text), &got); err != nil {
		t.Fatalf("stdout is not JSON: %q", out.text)
	}
	return got, stderr.String()
}

func TestFailuresJoinsNoticesWithNodeAndInputs(t *testing.T) {
	f := newFakeFailuresBackend(t, map[string]string{
		"/v1/executions/exec-parent/output": failuresOutputFixture,
		"/v2/task-executions?exec-parent":   parentTaskExecutionsFixture,
		"/v1/executions/exec-child/state":   childStateFixture,
	})
	got, stderr := runFailures(t, f, "exec-parent")

	if got.ExecutionID != "exec-parent" {
		t.Errorf("executionId = %q", got.ExecutionID)
	}
	if len(got.Failures) != 3 {
		t.Fatalf("want 3 source failures (non-source and warning notices ignored), got %d: %+v", len(got.Failures), got.Failures)
	}
	if !strings.Contains(stderr, "# 3 failed sources") {
		t.Errorf("stderr footer missing: %q", stderr)
	}

	// Details present: provider response and status from the notice.
	d := got.Failures[0]
	if d.SourceID != "DEMO-CREATE-CLIENT" || d.SourceVersion == nil || *d.SourceVersion != "v1" {
		t.Errorf("source = %s %v", d.SourceID, d.SourceVersion)
	}
	if d.Message != "HTTP 400 - seller not found" {
		t.Errorf("message keeps the prefix: %q", d.Message)
	}
	if d.StatusCode == nil || *d.StatusCode != 400 {
		t.Errorf("statusCode = %v", d.StatusCode)
	}
	body, _ := json.Marshal(d.ProviderResponse)
	if !strings.Contains(string(body), `"E-12"`) {
		t.Errorf("providerResponse = %s", body)
	}
	if d.Node == nil || *d.Node != "create-client-1a2b3c" {
		t.Errorf("node = %v", d.Node)
	}
	if d.SentInputs["seller_id"] != 17.0 || d.SentInputs["group_id"] != 12.0 {
		t.Errorf("sentInputs = %v", d.SentInputs)
	}
	if _, leaked := d.SentInputs["_task_outputs"]; leaked {
		t.Errorf("internal context keys must be dropped: %v", d.SentInputs)
	}
	if d.Trail == nil || len(d.Trail) != 0 {
		t.Errorf("a failure of the run itself has an empty trail, got %v", d.Trail)
	}

	// Older notice: no sourceId field, identifiers from the prefix, status from "HTTP 503".
	o := got.Failures[1]
	if o.SourceID != "XYZ-PUB-0001" || o.SourceVersion == nil || *o.SourceVersion != "v2" {
		t.Errorf("prefix parse = %s %v", o.SourceID, o.SourceVersion)
	}
	if o.StatusCode == nil || *o.StatusCode != 503 || o.ProviderResponse != nil {
		t.Errorf("status = %v providerResponse = %v", o.StatusCode, o.ProviderResponse)
	}
	if o.Node == nil || *o.Node != "registry-9f8e7d" {
		t.Errorf("node = %v", o.Node)
	}

	// Sub-flow: trail kept, message without it, node from the child's /state (no task executions there).
	s := got.Failures[2]
	if s.Message != "Could not reach the registry" {
		t.Errorf("message keeps the sub-flow trail: %q", s.Message)
	}
	if len(s.Trail) != 2 || s.Trail[0]["executionId"] != "exec-child" {
		t.Errorf("trail = %v", s.Trail)
	}
	if s.StatusCode != nil {
		t.Errorf("no HTTP status in this message, got %v", *s.StatusCode)
	}
	if s.Node == nil || *s.Node != "registry-check-4d5e6f" || s.SentInputs["personId"] != "0000000001" {
		t.Errorf("node = %v sentInputs = %v", s.Node, s.SentInputs)
	}
}

func TestFailuresAnswersWithNullsWhenEnrichmentCannotBeRead(t *testing.T) {
	// Task executions and /state both 404: the command still answers, with nulls.
	f := newFakeFailuresBackend(t, map[string]string{
		"/v1/executions/exec-parent/output": failuresOutputFixture,
	})
	got, _ := runFailures(t, f, "exec-parent")
	if len(got.Failures) != 3 {
		t.Fatalf("got %d failures", len(got.Failures))
	}
	for _, fl := range got.Failures {
		if fl.Node != nil || fl.SentInputs != nil {
			t.Errorf("%s: node/sentInputs must be null, got %v %v", fl.SourceID, fl.Node, fl.SentInputs)
		}
	}
	if got.Failures[0].StatusCode == nil || *got.Failures[0].StatusCode != 400 {
		t.Errorf("notice details still answer the status")
	}
	stateTried := false
	for _, c := range f.calls {
		if c == "/v1/executions/exec-parent/state" {
			stateTried = true
		}
	}
	if !stateTried {
		t.Errorf("/state fallback not tried, calls = %v", f.calls)
	}
	// Each run is read once, however many failures it has.
	count := 0
	for _, c := range f.calls {
		if c == "/v2/task-executions?exec-parent" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("task executions of the run read %d times", count)
	}
}

func TestFailuresWithoutSourceFailuresIsAnEmptyList(t *testing.T) {
	f := newFakeFailuresBackend(t, map[string]string{
		"/v1/executions/exec-ok/output": `{"id":"exec-ok","notices":[{"message":"Manual review","severity":"error"}]}`,
	})
	got, stderr := runFailures(t, f, "exec-ok")
	if got.Failures == nil || len(got.Failures) != 0 {
		t.Errorf("failures must be [] not null: %+v", got.Failures)
	}
	if !strings.Contains(stderr, "# 0 failed sources") {
		t.Errorf("stderr = %q", stderr)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "/v2/task-executions") {
			t.Errorf("no enrichment read without failures, got %v", f.calls)
		}
	}
}

func TestFailuresMissingExecutionIsAnError(t *testing.T) {
	f := newFakeFailuresBackend(t, map[string]string{})
	routeLoadClientTo(t, f.URL)
	cmd := makeExFailuresCmd()
	cmd.SetArgs([]string{"nope"})
	cmd.SetErr(&strings.Builder{})
	cmd.SilenceUsage = true
	if err := cmd.Execute(); err == nil {
		t.Fatal("a 404 on /output must fail the command")
	}
}

func TestFailureTrailFromAnOlderMessage(t *testing.T) {
	n := executionNotice{Message: "[XYZ-PUB-0002 - v1] timeout (subflow kyc-person, item 106) (subflow kyb)", Severity: "error"}
	id, version, message, ok := parseSourceFailureNotice(n)
	if !ok || id != "XYZ-PUB-0002" || *version != "v1" || message != "timeout" {
		t.Fatalf("parse = %v %q %v %q", ok, id, version, message)
	}
	trail := failureTrail(n)
	if len(trail) != 2 || trail[0]["workflowAlias"] != "kyc-person" || trail[0]["item"] != 106 || trail[1]["workflowAlias"] != "kyb" {
		t.Fatalf("trail = %v", trail)
	}
	if _, has := trail[1]["item"]; has {
		t.Errorf("a level without item must not carry one: %v", trail[1])
	}
	if failedRunOf("exec-parent", trail) != "" {
		t.Errorf("a trail without execution ids has no known failed run")
	}
}

func TestMatchEnvelopePrefersTheSameReasonAndLatestAttempt(t *testing.T) {
	v1 := "v1"
	envs := []sourceEnvelope{
		{node: "a", attempt: 1, envelope: map[string]any{"sourceId": "S", "version": "v1", "isSuccess": false, "errorMessage": "HTTP 500"}},
		{node: "b", attempt: 1, envelope: map[string]any{"sourceId": "S", "version": "v1", "isSuccess": false, "errorMessage": "HTTP 400"}},
		{node: "c", attempt: 2, envelope: map[string]any{"sourceId": "S", "version": "v1", "isSuccess": false, "errorMessage": "HTTP 500"}},
		{node: "d", attempt: 3, envelope: map[string]any{"sourceId": "S", "version": "v1", "isSuccess": true}},
		{node: "e", attempt: 3, envelope: map[string]any{"sourceId": "S", "version": "v2", "isSuccess": false, "errorMessage": "HTTP 400"}},
	}
	if m := matchEnvelope(envs, "S", &v1, "HTTP 400"); m == nil || m.node != "b" {
		t.Errorf("same reason must win, got %+v", m)
	}
	if m := matchEnvelope(envs, "S", &v1, "other"); m == nil || m.node != "c" {
		t.Errorf("latest failed attempt must win, got %+v", m)
	}
	if m := matchEnvelope(envs, "T", &v1, ""); m != nil {
		t.Errorf("another source must not match, got %+v", m)
	}
}

func TestFailuresKeepNumbersAsWritten(t *testing.T) {
	f := newFakeFailuresBackend(t, map[string]string{
		"/v1/executions/exec-parent/output": failuresOutputFixture,
		"/v2/task-executions?exec-parent":   parentTaskExecutionsFixture,
	})
	routeLoadClientTo(t, f.URL)
	cmd := makeExFailuresCmd()
	cmd.SetArgs([]string{"exec-parent"})
	cmd.SetErr(&strings.Builder{})
	out := captureStdoutOf(t, cmd.Execute)
	if out.err != nil {
		t.Fatalf("command failed: %v", out.err)
	}
	// 17.0 sent where an integer was expected is the bug being debugged: it must not print as 17.
	if !strings.Contains(out.text, `"seller_id":17.0`) && !strings.Contains(out.text, `"seller_id": 17.0`) {
		t.Errorf("sentInputs lost the 17.0 as written: %s", out.text)
	}
}

func TestFailuresNon2xxOutputIsAnError(t *testing.T) {
	f := &fakeFailuresBackend{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte(`{"message":"redirect unavailable"}`))
	}))
	t.Cleanup(f.Server.Close)
	routeLoadClientTo(t, f.URL)
	cmd := makeExFailuresCmd()
	cmd.SetArgs([]string{"exec-parent"})
	cmd.SetErr(&strings.Builder{})
	if out := captureStdoutOf(t, cmd.Execute); out.err == nil {
		t.Fatalf("a 302 from /output must fail the command, got stdout %q", out.text)
	}
}
