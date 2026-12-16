package cmd

import (
	"encoding/json"
	"testing"
)

func TestParseRetentionReadsDaysByDefaultAndUnits(t *testing.T) {
	cases := map[string]int{
		"1": 1440, "90": 90 * 1440, "30d": 30 * 1440, "12h": 720, "1h": 60,
		"60m": 60, "90m": 90, " 2H ": 120, "3650": 3650 * 1440, "3650d": 3650 * 1440,
	}
	for raw, want := range cases {
		got, err := parseRetention(raw)
		if err != nil || got != want {
			t.Fatalf("%q: got %d, %v; want %d", raw, got, err, want)
		}
	}
	body, _ := retentionBody("12h")
	var sent map[string]int
	if err := json.Unmarshal(body, &sent); err != nil || len(sent) != 1 || sent["retentionMinutes"] != 720 {
		t.Fatalf("body %s", body)
	}
}

func TestParseRetentionRejectsAnythingElse(t *testing.T) {
	for _, raw := range []string{"0", "-5", "59m", "0h", "3651", "3651d", "87601h", "1.5", "30x", "", "ninety", "h", "99999999999999999999"} {
		if _, err := parseRetention(raw); err == nil {
			t.Fatalf("%q: expected an error", raw)
		}
	}
}

func TestAttachmentsRetentionPath(t *testing.T) {
	if got := attachmentsRetentionPath("my-wf"); got != "/v2/workflows/my-wf/attachments-retention" {
		t.Fatalf("got %s", got)
	}
}

func TestWithIncludeExpired(t *testing.T) {
	cases := map[string]struct {
		path    string
		include bool
		want    string
	}{
		"off keeps the path":         {"/v1/executions/e/output/attachments", false, "/v1/executions/e/output/attachments"},
		"on without a query":         {"/v1/executions/e/output/attachments", true, "/v1/executions/e/output/attachments?include-expired=true"},
		"on after an existing query": {"/v1/executions/e/output/subflow-attachments?page=1&per-page=50", true, "/v1/executions/e/output/subflow-attachments?page=1&per-page=50&include-expired=true"},
	}
	for name, c := range cases {
		if got := withIncludeExpired(c.path, c.include); got != c.want {
			t.Fatalf("%s: got %s", name, got)
		}
	}
}

func TestTheRetentionGroupIsRegisteredUnderWorkflowsV2(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"workflows-v2", "attachments-retention", "set"})
	if err != nil || cmd.Name() != "set" {
		t.Fatalf("not registered: %v", err)
	}
}

func TestBatchWarningOnlyUnderOneDay(t *testing.T) {
	for _, minutes := range []int{60, 720, minutesPerDay - 1} {
		if batchWarning(minutes) == "" {
			t.Errorf("%d minutes: expected the batch note", minutes)
		}
	}
	for _, minutes := range []int{minutesPerDay, 90 * minutesPerDay} {
		if batchWarning(minutes) != "" {
			t.Errorf("%d minutes: expected no note", minutes)
		}
	}
}
