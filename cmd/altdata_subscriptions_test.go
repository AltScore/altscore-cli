package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// HQ-2340: the CLI reads and edits the same enabled-sources list as the Hub.
func newFakeSubscriptionsBackend(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		switch {
		case r.Method == "GET" && r.URL.Path == enabledSourcesPath:
			_ = json.NewEncoder(w).Encode(map[string]any{"sourceIds": []string{"ECU-PUB-0001", "INT-PUB-0006"}})
		case strings.HasPrefix(r.URL.Path, enabledSourcesPath+"/") && (r.Method == "POST" || r.Method == "DELETE"):
			_ = json.NewEncoder(w).Encode(map[string]any{"altdataPackages": map[string]any{}})
		case strings.HasPrefix(r.URL.Path, enabledSourcesPath+"/"):
			http.Error(w, "method", http.StatusMethodNotAllowed)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestSubscriptionsListPrintsTheEnabledIds(t *testing.T) {
	srv, _ := newFakeSubscriptionsBackend(t)
	routeLoadClientTo(t, srv.URL)
	cmd := makeAltdataSubscriptionsCmd()
	cmd.SetArgs([]string{"list"})

	out := captureStdoutOf(t, cmd.Execute)

	if out.err != nil {
		t.Fatal(out.err)
	}
	var ids []string
	if err := json.Unmarshal([]byte(out.text), &ids); err != nil {
		t.Fatalf("stdout is not a JSON list: %q", out.text)
	}
	if strings.Join(ids, ",") != "ECU-PUB-0001,INT-PUB-0006" {
		t.Errorf("got %v", ids)
	}
}

func TestSubscriptionsEnableAndDisableHitOneSource(t *testing.T) {
	srv, calls := newFakeSubscriptionsBackend(t)
	routeLoadClientTo(t, srv.URL)
	for _, args := range [][]string{{"enable", "ECU-PUB-0002"}, {"disable", "ECU-PUB-0002"}} {
		cmd := makeAltdataSubscriptionsCmd()
		cmd.SetArgs(args)
		cmd.SetErr(&strings.Builder{})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	want := []string{
		"POST " + enabledSourcesPath + "/ECU-PUB-0002",
		"DELETE " + enabledSourcesPath + "/ECU-PUB-0002",
	}
	if strings.Join(*calls, "|") != strings.Join(want, "|") {
		t.Errorf("got %v, want %v", *calls, want)
	}
}
