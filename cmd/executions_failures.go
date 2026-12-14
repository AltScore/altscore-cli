package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// `executions failures` answers "which data sources failed in this run, and why" in
// one call. The notices on /v1/executions/{id}/output are the source of truth for
// WHICH sources failed (the same notices the Hub's "missing information" card reads,
// see altscore-ai-chat lib/executions/source-failure-notices.ts); the node that ran
// the source and the inputs it was sent come from the run's altdata task executions,
// best effort: a run whose enrichment cannot be read still answers, with nulls.

// sourceNoticePrefix is Borrower Central's "[sourceId - version] " on a source-failure
// notice. Older notices carry only this, no sourceId field.
var sourceNoticePrefix = regexp.MustCompile(`^\[([^\s\]]+)\s*-\s*([^\]]+)\]\s*`)

// subflowTrailTail is what a notice that came up from a sub-flow carries at the end of
// its message, once per level, innermost first: " (subflow kyc) (subflow kyb, item 3)".
var subflowTrailTail = regexp.MustCompile(`(?:\s*\(subflow [^()]*\))+\s*$`)

var subflowTrailStep = regexp.MustCompile(`\(subflow ([^(),]+?)(?:, item (\d+))?\)`)

// providerHTTPStatus reads the status off "HTTP 400" / "HTTP 400 - reason", which is
// how a direct source's failure reads before the notice carried `details`.
var providerHTTPStatus = regexp.MustCompile(`^HTTP (\d{3})\b`)

// maxFailureRunsResolved caps how many distinct runs (this one plus the sub-flow runs
// the failures came up from) are read for node and inputs. A fan-out over hundreds of
// rows would otherwise cost hundreds of reads; past the cap those fields are null.
const maxFailureRunsResolved = 20

// maxTaskExecutionPages bounds the walk of one run's altdata task executions.
const maxTaskExecutionPages = 10

type executionNotice struct {
	Message       any              `json:"message"`
	Severity      string           `json:"severity"`
	SourceID      *string          `json:"sourceId"`
	SourceVersion *string          `json:"sourceVersion"`
	Trail         []map[string]any `json:"trail"`
	Details       map[string]any   `json:"details"`
}

type sourceFailure struct {
	Node             *string          `json:"node"`
	SourceID         string           `json:"sourceId"`
	SourceVersion    *string          `json:"sourceVersion"`
	Message          string           `json:"message"`
	StatusCode       *int             `json:"statusCode"`
	ProviderResponse any              `json:"providerResponse"`
	SentInputs       map[string]any   `json:"sentInputs"`
	Trail            []map[string]any `json:"trail"`
}

type executionFailures struct {
	ExecutionID string          `json:"executionId"`
	Failures    []sourceFailure `json:"failures"`
}

// sourceEnvelope is one source's result inside an altdata node's output.
type sourceEnvelope struct {
	node       string
	attempt    int
	envelope   map[string]any
	nodeInputs map[string]any
}

// parseSourceFailureNotice mirrors the Hub's parseSourceFailureNotice: an error that
// names a source through the sourceId field or through the "[id - version] " prefix.
// The message comes back without that prefix and without the sub-flow trail.
func parseSourceFailureNotice(n executionNotice) (sourceID string, version *string, message string, ok bool) {
	if n.Severity != "error" {
		return "", nil, "", false
	}
	raw, _ := n.Message.(string)
	match := sourceNoticePrefix.FindStringSubmatch(raw)
	if n.SourceID != nil && *n.SourceID != "" {
		sourceID = *n.SourceID
		if n.SourceVersion != nil && *n.SourceVersion != "" {
			v := *n.SourceVersion
			version = &v
		}
	} else if match != nil {
		sourceID = match[1]
		v := strings.TrimSpace(match[2])
		version = &v
	}
	if sourceID == "" {
		return "", nil, "", false
	}
	message = sourceNoticePrefix.ReplaceAllString(raw, "")
	message = strings.TrimSpace(subflowTrailTail.ReplaceAllString(message, ""))
	return sourceID, version, message, true
}

// failureTrail is where a notice came from, innermost level first, the order Borrower
// Central sends it in. A notice stored before `trail` existed says it only in words, so
// the same path is read from its message, without execution ids.
func failureTrail(n executionNotice) []map[string]any {
	if len(n.Trail) > 0 {
		return n.Trail
	}
	raw, _ := n.Message.(string)
	tail := subflowTrailTail.FindString(raw)
	steps := []map[string]any{}
	for _, m := range subflowTrailStep.FindAllStringSubmatch(tail, -1) {
		step := map[string]any{"workflowAlias": strings.TrimSpace(m[1])}
		if m[2] != "" {
			if item, err := strconv.Atoi(m[2]); err == nil {
				step["item"] = item
			}
		}
		steps = append(steps, step)
	}
	return steps
}

// failedRunOf is the run the source failed in: the innermost trail level's execution,
// or the run itself when the failure did not come up from a sub-flow. "" when the
// trail has no execution ids (an older notice).
func failedRunOf(executionID string, trail []map[string]any) string {
	if len(trail) == 0 {
		return executionID
	}
	id, _ := trail[0]["executionId"].(string)
	return id
}

// decodeJSON keeps numbers as written (json.Number): a provider body or an input
// that says 178.0 must print as 178.0, which is the difference being debugged.
func decodeJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(v)
}

func isOK(status int) bool { return status >= 200 && status < 300 }

func statusCodeOf(v any) *int {
	switch n := v.(type) {
	case json.Number:
		if i, err := strconv.Atoi(n.String()); err == nil {
			return &i
		}
	case float64:
		i := int(n)
		return &i
	case int:
		return &n
	case string:
		if i, err := strconv.Atoi(n); err == nil {
			return &i
		}
	}
	return nil
}

func withoutInternalKeys(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	return out
}

// envelopesOfNodeOutput reads the per-source envelopes out of one altdata node's
// output: under sources_output_packages (as stored), or the output itself when it is
// already keyed by source id.
func envelopesOfNodeOutput(out map[string]any) map[string]map[string]any {
	packages, _ := out["sources_output_packages"].(map[string]any)
	if packages == nil {
		packages, _ = out["sourcesOutputPackages"].(map[string]any)
	}
	if packages == nil {
		packages = out
	}
	envelopes := map[string]map[string]any{}
	for key, v := range packages {
		env, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if _, isEnvelope := env["isSuccess"]; !isEnvelope {
			continue
		}
		envelopes[key] = env
	}
	return envelopes
}

// envelopesFromTaskExecutions reads the altdata task executions of a run
// (GET /v2/task-executions answers a JSON list).
func envelopesFromTaskExecutions(pages []json.RawMessage) []sourceEnvelope {
	var found []sourceEnvelope
	for _, page := range pages {
		var rows []struct {
			TaskAlias       string         `json:"taskAlias"`
			TaskType        string         `json:"taskType"`
			WorkflowAttempt int            `json:"workflowAttempt"`
			Input           map[string]any `json:"input"`
			Output          map[string]any `json:"output"`
		}
		if decodeJSON(page, &rows) != nil {
			continue
		}
		for _, row := range rows {
			if row.TaskType != "" && row.TaskType != "altdata-enrichment" {
				continue
			}
			for key, env := range envelopesOfNodeOutput(row.Output) {
				if _, has := env["sourceId"]; !has {
					env["sourceId"] = key
				}
				found = append(found, sourceEnvelope{node: row.TaskAlias, attempt: row.WorkflowAttempt, envelope: env, nodeInputs: row.Input})
			}
		}
	}
	return found
}

// envelopesFromState reads GET /v1/executions/{id}/state: task outputs keyed by task
// alias, under state.data_flow.task_outputs (v2 engine).
func envelopesFromState(body json.RawMessage) []sourceEnvelope {
	var resp map[string]any
	if decodeJSON(body, &resp) != nil {
		return nil
	}
	state, _ := resp["state"].(map[string]any)
	if state == nil {
		state = resp
	}
	flow, _ := state["data_flow"].(map[string]any)
	outputs, _ := flow["task_outputs"].(map[string]any)
	var found []sourceEnvelope
	for alias, v := range outputs {
		out, ok := v.(map[string]any)
		if !ok {
			continue
		}
		for key, env := range envelopesOfNodeOutput(out) {
			if _, has := env["sourceId"]; !has {
				env["sourceId"] = key
			}
			found = append(found, sourceEnvelope{node: alias, envelope: env})
		}
	}
	return found
}

// matchEnvelope picks the failed envelope of this source: the version must agree when
// both sides know it; one whose errorMessage is the notice's reason wins, then the
// latest attempt.
func matchEnvelope(envelopes []sourceEnvelope, sourceID string, version *string, message string) *sourceEnvelope {
	var best *sourceEnvelope
	bestScore := -1
	for i := range envelopes {
		e := &envelopes[i]
		if id, _ := e.envelope["sourceId"].(string); id != sourceID {
			continue
		}
		if ok, _ := e.envelope["isSuccess"].(bool); ok {
			continue
		}
		if v, _ := e.envelope["version"].(string); v != "" && version != nil && v != *version {
			continue
		}
		score := e.attempt
		if msg, _ := e.envelope["errorMessage"].(string); msg != "" && msg == message {
			score += 1 << 20
		}
		if score > bestScore {
			best, bestScore = e, score
		}
	}
	return best
}

// buildSourceFailures turns the run's notices into failures. envelopesOf answers the
// altdata envelopes of one run (nil when they cannot be read); it is asked at most once
// per run and for at most maxFailureRunsResolved runs.
func buildSourceFailures(executionID string, notices []executionNotice, envelopesOf func(runID string) []sourceEnvelope) (failures []sourceFailure, skippedRuns int) {
	failures = []sourceFailure{}
	cache := map[string][]sourceEnvelope{}
	skipped := map[string]bool{}
	for _, n := range notices {
		sourceID, version, message, ok := parseSourceFailureNotice(n)
		if !ok {
			continue
		}
		trail := failureTrail(n)
		f := sourceFailure{SourceID: sourceID, SourceVersion: version, Message: message, Trail: trail}

		if body, has := n.Details["body"]; has {
			f.ProviderResponse = body
		}
		f.StatusCode = statusCodeOf(n.Details["statusCode"])

		var match *sourceEnvelope
		if run := failedRunOf(executionID, trail); run != "" {
			envs, seen := cache[run]
			if !seen && len(cache) < maxFailureRunsResolved {
				envs = envelopesOf(run)
				cache[run] = envs
				seen = true
			}
			if !seen {
				skipped[run] = true
			}
			match = matchEnvelope(envs, sourceID, version, message)
		}
		if match != nil {
			node := match.node
			if node != "" {
				f.Node = &node
			}
			if inputs, _ := match.envelope["inputs"].(map[string]any); len(inputs) > 0 {
				f.SentInputs = withoutInternalKeys(inputs)
			} else if len(match.nodeInputs) > 0 {
				f.SentInputs = withoutInternalKeys(match.nodeInputs)
			}
			if errDetails, _ := match.envelope["errorDetails"].(map[string]any); errDetails != nil {
				if f.ProviderResponse == nil {
					f.ProviderResponse = errDetails["body"]
				}
				if f.StatusCode == nil {
					f.StatusCode = statusCodeOf(errDetails["statusCode"])
				}
			}
		}
		if f.StatusCode == nil {
			if m := providerHTTPStatus.FindStringSubmatch(message); m != nil {
				f.StatusCode = statusCodeOf(m[1])
			}
		}
		failures = append(failures, f)
	}
	return failures, len(skipped)
}

// fetchRunEnvelopes reads one run's altdata envelopes: its altdata task executions
// first (they carry the node alias and its inputs), then /state. Any failure along
// the way means "unknown", never an error of the command.
func fetchRunEnvelopes(c *client.Client, runID string) []sourceEnvelope {
	var pages []json.RawMessage
	for page := 1; page <= maxTaskExecutionPages; page++ {
		path := fmt.Sprintf("/v2/task-executions?workflow-execution-id=%s&task-type=altdata-enrichment&per-page=100&page=%d", url.QueryEscape(runID), page)
		data, status, err := c.Do("GET", "borrower_central", path, nil)
		if err != nil || !isOK(status) {
			break
		}
		pages = append(pages, data)
		var rows []json.RawMessage
		if json.Unmarshal(data, &rows) != nil || len(rows) < 100 {
			break
		}
	}
	if envs := envelopesFromTaskExecutions(pages); len(envs) > 0 {
		return envs
	}
	data, status, err := c.Do("GET", "borrower_central", fmt.Sprintf("/v1/executions/%s/state", url.PathEscape(runID)), nil)
	if err != nil || !isOK(status) {
		return nil
	}
	return envelopesFromState(data)
}

func makeExFailuresCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "failures <execution-id>",
		Short: "Show which data sources failed in an execution, and why",
		Long: `Which data sources failed in a workflow execution (and the sub-flows it ran),
with the provider's reason and what was sent, in one JSON answer.

Reads the execution's notices (GET /v1/executions/{id}/output): a source failure is
an error notice that names a source, through its sourceId or its "[id - version] "
prefix. Node and inputs come from the run's altdata task executions
(GET /v2/task-executions), falling back to /v1/executions/{id}/state; when neither
answers they are null. The command never fails for that.

Answer:
  {"executionId": "...", "failures": [ {
     "node":             task alias of the altdata node that ran the source, or null
     "sourceId", "sourceVersion"
     "message":          the notice's reason, without the "[id - version] " prefix
                         and the sub-flow trail
     "statusCode":       the provider's HTTP status, or null. From the notice's
                         details, else the source's errorDetails, else "HTTP <n>"
                         at the start of the message
     "providerResponse": the provider's response body, or null. Only direct
                         (tenant-configured) sources carry it, and only on runs of a
                         backend that records it
     "sentInputs":       the inputs the source was called with, or null
     "trail":            the sub-flows the failure came up through, innermost first,
                         each {workflowAlias, executionId?, item?}; [] for the run itself
  } ]}

One entry per failure notice, in the notices' order. Node and inputs are read for at
most 20 distinct runs (the run and its failing sub-flow runs); past that they are null.
Exit code 0 even when sources failed; the count goes to stderr.`,
		Example: `  altscore executions failures <execution-id>
  altscore executions failures <execution-id> | jq '.failures[] | {sourceId, statusCode, providerResponse}'
  altscore executions failures <execution-id> | jq '.failures | group_by(.sourceId) | map({source: .[0].sourceId, n: length})'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			executionID := args[0]
			data, status, err := c.Do("GET", "borrower_central", fmt.Sprintf("/v1/executions/%s/output", url.PathEscape(executionID)), nil)
			if err != nil {
				return err
			}
			if !isOK(status) {
				return fmt.Errorf("/output answered HTTP %d", status)
			}
			var out struct {
				Notices []executionNotice `json:"notices"`
			}
			if err := decodeJSON(data, &out); err != nil {
				return fmt.Errorf("/output returned malformed JSON: %w", err)
			}
			failures, skipped := buildSourceFailures(executionID, out.Notices, func(runID string) []sourceEnvelope {
				return fetchRunEnvelopes(c, runID)
			})
			if err := output.JSON(executionFailures{ExecutionID: executionID, Failures: failures}); err != nil {
				return err
			}
			if skipped > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "# node and sentInputs not read for %d more sub-flow runs (cap %d)\n", skipped, maxFailureRunsResolved)
			}
			noun := "sources"
			if len(failures) == 1 {
				noun = "source"
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "# %d failed %s\n", len(failures), noun)
			return nil
		},
	}
}
