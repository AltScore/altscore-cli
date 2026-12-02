package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A backend with versions of one alias: `statuses` maps a version id to its status.
func openDraftBackend(t *testing.T, statuses map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/workflows" {
			rows := []map[string]any{}
			version := 1
			for id, status := range statuses {
				if status == r.URL.Query().Get("status") {
					rows = append(rows, map[string]any{"id": id, "alias": "my-wf", "status": status, "version": version + 1})
				}
			}
			_ = json.NewEncoder(w).Encode(rows)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v2/workflows/")
		status, ok := statuses[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "alias": "my-wf", "status": status, "version": 1})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFollowUpOpenDraft_WarnsWithoutTheFlag(t *testing.T) {
	srv := openDraftBackend(t, map[string]string{"v1": "ACTIVE", "v2": "DRAFT"})
	var errb bytes.Buffer
	wrote := ""
	followUpOpenDraft(newTestClient(t, srv.URL), "v1", false, &errb, func(id string) error { wrote = id; return nil })
	if wrote != "" {
		t.Fatalf("wrote to %q without --also-draft", wrote)
	}
	if !strings.Contains(errb.String(), "WARNING: draft v2 (v2) is open") || !strings.Contains(errb.String(), "--also-draft") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

func TestFollowUpOpenDraft_WritesTheDraftWithTheFlag(t *testing.T) {
	srv := openDraftBackend(t, map[string]string{"v1": "ACTIVE", "v2": "DRAFT"})
	var errb bytes.Buffer
	wrote := ""
	followUpOpenDraft(newTestClient(t, srv.URL), "v1", true, &errb, func(id string) error { wrote = id; return nil })
	if wrote != "v2" {
		t.Fatalf("wrote to %q, want the draft v2", wrote)
	}
	if !strings.Contains(errb.String(), "also applied to draft v2") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

func TestFollowUpOpenDraft_SilentWithoutADraftOrOnADraft(t *testing.T) {
	for name, tc := range map[string]struct {
		statuses map[string]string
		target   string
	}{
		"active, no draft": {map[string]string{"v1": "ACTIVE"}, "v1"},
		"writing a draft":  {map[string]string{"v1": "ACTIVE", "v2": "DRAFT"}, "v2"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := openDraftBackend(t, tc.statuses)
			var errb bytes.Buffer
			wrote := ""
			followUpOpenDraft(newTestClient(t, srv.URL), tc.target, true, &errb, func(id string) error { wrote = id; return nil })
			if wrote != "" || errb.Len() != 0 {
				t.Fatalf("wrote %q, stderr %q: want nothing", wrote, errb.String())
			}
		})
	}
}

func TestFollowUpOpenDraft_ALookupFailureNeverFailsTheWrite(t *testing.T) {
	srv := openDraftBackend(t, map[string]string{})
	var errb bytes.Buffer
	followUpOpenDraft(newTestClient(t, srv.URL), "missing", true, &errb, func(string) error {
		t.Fatal("no draft write expected")
		return nil
	})
	if !strings.Contains(errb.String(), "could not check for an open draft") {
		t.Fatalf("stderr = %q", errb.String())
	}
}
