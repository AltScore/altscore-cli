package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// Source transformers: tenant-authored Python that turns ONE source's response into the
// values a workflow needs. Keyed by (sourceId, version, alias), served by Borrower Central
// under /v2/workflows/sources/{sourceId}/transformers. An altdata-enrichment node selects
// them per source with sourcesConfig[].transformers and publishes their output at
// task_outputs.<node>.transformed.<sourceId>.<alias>.<field>.
//
// Edits are LIVE (no pinning): every workflow that selects a transformer runs the saved
// code on its next execution. That is why the server runs the transformer's saved tests on
// every PUT and refuses the save while one fails, and why the CLI renders that refusal as a
// per-test report instead of a flattened one-line error.

const sourceTransformersBasePath = "/v2/workflows/sources"

// Mirrors Borrower Central's TRANSFORMER_ALIAS_RE: the alias is an address inside a dotted
// reference, so "." and "-" are excluded.
var transformerAliasPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func transformerAliasProblem(alias string) string {
	if alias == "" {
		return "a transformer alias is required"
	}
	if !transformerAliasPattern.MatchString(alias) {
		return fmt.Sprintf("transformer alias %q must be lowercase letters, digits or '_', start with a letter, "+
			"and be at most 64 characters (use `name` for a human-readable title)", alias)
	}
	if alias == "preview" { // BC reserves it: it is also an endpoint next to /{version}/{alias}
		return fmt.Sprintf("transformer alias %q is reserved; choose another", alias)
	}
	return ""
}

func sourceTransformersPath(sourceID string, segments ...string) string {
	p := sourceTransformersBasePath + "/" + url.PathEscape(sourceID) + "/transformers"
	for _, s := range segments {
		p += "/" + url.PathEscape(s)
	}
	return p
}

// transformerSpec is the file `apply`, `test` and `preview` read. It is a superset of the
// DTO `get` prints, so `get > spec.json`, edit, `apply --file spec.json` round-trips:
// the server-owned keys of the DTO (id, reference, createdAt, ...) are ignored here.
type transformerSpec struct {
	SourceID      string `json:"sourceId,omitempty"`
	SourceVersion string `json:"sourceVersion,omitempty"`
	// `version` is accepted as a shorthand for sourceVersion.
	Version string `json:"version,omitempty"`
	Alias   string `json:"alias,omitempty"`
	Name    string `json:"name,omitempty"`
	// Pointer: PUT replaces the whole transformer, so an omitted description clears it
	// exactly like an explicit null; the pointer only keeps the body minimal.
	Description *string `json:"description,omitempty"`
	Code        string  `json:"code,omitempty"`
	// Path to a .py file holding the code, relative to the spec file's directory.
	CodeFile      string          `json:"codeFile,omitempty"`
	CodeFileSnake string          `json:"code_file,omitempty"`
	Fields        json.RawMessage `json:"fields,omitempty"`
	Tests         json.RawMessage `json:"tests,omitempty"`
}

// transformerKey is (sourceId, version, alias), resolved from flags and the spec.
type transformerKey struct {
	SourceID string
	Version  string
	Alias    string
}

// readTransformerSpec parses a spec file ("-" reads stdin) and inlines codeFile.
func readTransformerSpec(path string, stdin io.Reader) (*transformerSpec, error) {
	var raw []byte
	var err error
	baseDir := "."
	if path == "-" {
		raw, err = io.ReadAll(stdin)
		if err != nil {
			return nil, fmt.Errorf("cannot read the spec from stdin: %w", err)
		}
	} else {
		raw, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read spec file %q: %w", path, err)
		}
		baseDir = filepath.Dir(path)
	}
	var spec transformerSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("invalid JSON in transformer spec %s: %w", path, err)
	}
	codeFile := spec.CodeFile
	if codeFile == "" {
		codeFile = spec.CodeFileSnake
	}
	if codeFile != "" {
		if spec.Code != "" {
			return nil, fmt.Errorf("transformer spec %s sets both `code` and `codeFile`; keep one", path)
		}
		resolved := codeFile
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(baseDir, resolved)
		}
		code, err := os.ReadFile(resolved)
		if err != nil {
			return nil, fmt.Errorf("cannot read codeFile %q: %w", resolved, err)
		}
		spec.Code = string(code)
	}
	spec.CodeFile, spec.CodeFileSnake = "", ""
	return &spec, nil
}

func (s *transformerSpec) version() string {
	if s.SourceVersion != "" {
		return s.SourceVersion
	}
	return s.Version
}

// resolveTransformerKey merges the --source-id/--version/--alias flags with the spec. A
// flag that disagrees with the spec is refused rather than silently winning: PUT is live,
// and writing the wrong transformer changes running workflows.
func resolveTransformerKey(spec *transformerSpec, flags transformerKey, needAlias bool) (transformerKey, error) {
	var key transformerKey
	pick := func(name, flag, fromSpec string) (string, error) {
		if flag != "" && fromSpec != "" && flag != fromSpec {
			return "", fmt.Errorf("--%s %q disagrees with the spec's %q; drop one", name, flag, fromSpec)
		}
		if flag != "" {
			return flag, nil
		}
		return fromSpec, nil
	}
	var err error
	specSID, specVer, specAlias := "", "", ""
	if spec != nil {
		specSID, specVer, specAlias = spec.SourceID, spec.version(), spec.Alias
	}
	if key.SourceID, err = pick("source-id", flags.SourceID, specSID); err != nil {
		return key, err
	}
	if key.Version, err = pick("version", flags.Version, specVer); err != nil {
		return key, err
	}
	if key.Alias, err = pick("alias", flags.Alias, specAlias); err != nil {
		return key, err
	}
	if key.SourceID == "" {
		return key, fmt.Errorf("no source id: set `sourceId` in the spec or pass --source-id")
	}
	if key.Version == "" {
		return key, fmt.Errorf("no source version: set `sourceVersion` in the spec or pass --version (custom sources are always v1)")
	}
	if needAlias {
		if p := transformerAliasProblem(key.Alias); p != "" {
			return key, fmt.Errorf("%s: set `alias` in the spec or pass --alias", p)
		}
	}
	return key, nil
}

// checkSavedTestData refuses, before any request, a test the server would refuse: a saved
// test may not point at a package (a borrower's real response that can disappear).
func checkSavedTestData(tests json.RawMessage) error {
	if len(tests) == 0 || string(tests) == "null" {
		return nil
	}
	var list []map[string]any
	if err := json.Unmarshal(tests, &list); err != nil {
		return fmt.Errorf("`tests` must be a list of {name, data, check}: %w", err)
	}
	seen := map[string]bool{}
	for i, t := range list {
		name, _ := t["name"].(string)
		if name == "" {
			return fmt.Errorf("tests[%d] has no name", i)
		}
		if seen[name] {
			return fmt.Errorf("test name %q is used twice; names must be unique", name)
		}
		seen[name] = true
		if kind, _ := asMap(t["data"])["kind"].(string); kind == "package" {
			return fmt.Errorf("test %q uses data.kind \"package\", which only `preview` accepts: promote the package "+
				"to a test case first ('altscore source-test-cases from-package <packageId> --name <name>') and "+
				"reference it as {\"kind\": \"testCase\", \"ref\": \"<name>\"}", name)
		}
	}
	return nil
}

func (s *transformerSpec) requireCode() error {
	if strings.TrimSpace(s.Code) == "" {
		return fmt.Errorf("the spec has no code: set `code` or `codeFile`")
	}
	return nil
}

// putBody is SourceTransformerInput.
func (s *transformerSpec) putBody() (map[string]any, error) {
	if strings.TrimSpace(s.Name) == "" {
		return nil, fmt.Errorf("the spec has no `name` (the human-readable title)")
	}
	if err := s.requireCode(); err != nil {
		return nil, err
	}
	if err := checkSavedTestData(s.Tests); err != nil {
		return nil, err
	}
	body := map[string]any{"name": s.Name, "code": s.Code}
	if s.Description != nil {
		body["description"] = *s.Description
	}
	if len(s.Fields) > 0 {
		body["fields"] = s.Fields
	}
	if len(s.Tests) > 0 {
		body["tests"] = s.Tests
	}
	return body, nil
}

// runTestsBody is RunTestsInput.
func (s *transformerSpec) runTestsBody() (map[string]any, error) {
	if err := s.requireCode(); err != nil {
		return nil, err
	}
	if err := checkSavedTestData(s.Tests); err != nil {
		return nil, err
	}
	body := map[string]any{"code": s.Code, "tests": json.RawMessage("[]")}
	if len(s.Fields) > 0 {
		body["fields"] = s.Fields
	}
	if len(s.Tests) > 0 {
		body["tests"] = s.Tests
	}
	return body, nil
}

// testData returns the data block of the spec test called name.
func (s *transformerSpec) testData(name string) (map[string]any, error) {
	var list []map[string]any
	if len(s.Tests) > 0 {
		if err := json.Unmarshal(s.Tests, &list); err != nil {
			return nil, fmt.Errorf("`tests` must be a list of {name, data, check}: %w", err)
		}
	}
	names := make([]string, 0, len(list))
	for _, t := range list {
		n, _ := t["name"].(string)
		if n == name {
			data := asMap(t["data"])
			if data == nil {
				return nil, fmt.Errorf("test %q has no data", name)
			}
			return data, nil
		}
		names = append(names, n)
	}
	return nil, fmt.Errorf("the spec has no test named %q (tests: %s)", name, strings.Join(names, ", "))
}

// sourceTransformerRequest sends one request and returns the body of a 2xx; any other
// status goes through describe, which renders the structured refusals.
func sourceTransformerRequest(c *client.Client, method, path string, body any, describe func(int, serverErrorEnvelope) error) (json.RawMessage, int, error) {
	data, status, err := c.DoKeepBody(method, "borrower_central", path, body)
	if err != nil {
		return nil, status, err
	}
	if status >= 200 && status < 300 {
		return data, status, nil
	}
	env, ok := parseServerErrorEnvelope(data)
	if !ok {
		detail := strings.TrimSpace(string(data))
		if len(detail) > 400 {
			detail = detail[:400] + "..."
		}
		if detail == "" {
			return nil, status, fmt.Errorf("HTTP %d", status)
		}
		return nil, status, fmt.Errorf("HTTP %d: %s", status, detail)
	}
	if describe != nil {
		if err := describe(status, env); err != nil {
			return nil, status, err
		}
	}
	return nil, status, envelopeError(status, env)
}

// envelopeError formats the BC envelope like the client's default error policy does,
// preferring details.message (the sentence a refusal carries) over the generic one.
func envelopeError(status int, env serverErrorEnvelope) error {
	msg := fmt.Sprintf("HTTP %d %s", status, env.Code)
	detailMsg, _ := env.Details["message"].(string)
	switch {
	case detailMsg != "":
		msg += ": " + detailMsg
	case env.Message != "":
		msg += ": " + env.Message
	}
	if sub, _ := env.Details["errorSubCode"].(string); sub != "" {
		msg += " [errorSubCode=" + sub + "]"
	}
	var extras []string
	for k, v := range env.Details {
		if k == "errorSubCode" || k == "message" {
			continue
		}
		b, _ := json.Marshal(v)
		extras = append(extras, fmt.Sprintf("%s=%s", k, truncateForError(string(b))))
	}
	sort.Strings(extras)
	if len(extras) > 0 {
		msg += " (" + strings.Join(extras, ", ") + ")"
	}
	return errors.New(msg)
}

func compactJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	s := string(b)
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// renderTransformerTestReport prints a run-tests report one line per test, with every
// mismatch or error under the failing test.
func renderTransformerTestReport(w io.Writer, report map[string]any) {
	total, _ := report["total"].(float64)
	passed, _ := report["passed"].(float64)
	failed, _ := report["failed"].(float64)
	fmt.Fprintf(w, "# tests: %d/%d passed, %d failed\n", int(passed), int(total), int(failed))
	for _, r := range asSlice(report["results"]) {
		res := asMap(r)
		name, _ := res["name"].(string)
		ok, _ := res["passed"].(bool)
		verdict := "FAIL"
		if ok {
			verdict = "PASS"
		}
		line := fmt.Sprintf("#   %s  %s", verdict, name)
		if ms, has := res["durationMs"].(float64); has {
			line += fmt.Sprintf(" (%d ms)", int(ms))
		}
		fmt.Fprintln(w, line)
		if ok {
			continue
		}
		if e, _ := res["error"].(string); e != "" {
			for _, l := range strings.Split(strings.TrimRight(e, "\n"), "\n") {
				fmt.Fprintf(w, "#         error: %s\n", l)
			}
		}
		for _, m := range asSlice(res["mismatches"]) {
			mm := asMap(m)
			field := "output"
			if f, _ := mm["field"].(string); f != "" {
				field = f
			}
			fmt.Fprintf(w, "#         %s: expected %s, got %s\n", field, compactJSON(mm["expected"]), compactJSON(mm["got"]))
		}
	}
}

func renderTransformerUsages(w io.Writer, usages []any) {
	for _, u := range usages {
		um := asMap(u)
		fmt.Fprintf(w, "#   task %v v%v (%v), source version %v: %s\n",
			um["taskAlias"], um["taskVersion"], um["taskLabel"], um["sourceVersion"],
			strings.Join(stringsOf(asSlice(um["transformers"])), ", "))
	}
}

func stringsOf(items []any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, fmt.Sprint(it))
	}
	return out
}

func applySourceTransformer(c *client.Client, key transformerKey, body map[string]any, stderr io.Writer) (json.RawMessage, error) {
	path := sourceTransformersPath(key.SourceID, key.Version, key.Alias)
	data, _, err := sourceTransformerRequest(c, "PUT", path, body, func(status int, env serverErrorEnvelope) error {
		if sub, _ := env.Details["errorSubCode"].(string); sub == "SOURCE_TRANSFORMER_TESTS_FAILED" {
			report := asMap(env.Details["tests"])
			renderTransformerTestReport(stderr, report)
			failed, _ := report["failed"].(float64)
			total, _ := report["total"].(float64)
			return fmt.Errorf("transformer %s/%s/%s NOT saved: %d of %d test(s) failed (see above). "+
				"Fix the code or the test; 'altscore workflows-v2 sources transformers test --file <spec>' reruns them without saving",
				key.SourceID, key.Version, key.Alias, int(failed), int(total))
		}
		return nil
	})
	return data, err
}

func runSourceTransformerTests(c *client.Client, key transformerKey, body map[string]any, stderr io.Writer) (json.RawMessage, error) {
	path := sourceTransformersPath(key.SourceID, key.Version, "run-tests")
	data, _, err := sourceTransformerRequest(c, "POST", path, body, nil)
	if err != nil {
		return nil, err
	}
	var report map[string]any
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("decode run-tests report: %w", err)
	}
	renderTransformerTestReport(stderr, report)
	if failed, _ := report["failed"].(float64); failed > 0 {
		return data, &ExitCodeError{Code: 1, Err: fmt.Errorf("%d test(s) failed", int(failed))}
	}
	return data, nil
}

func previewSourceTransformer(c *client.Client, key transformerKey, body map[string]any, stderr io.Writer) (json.RawMessage, error) {
	path := sourceTransformersPath(key.SourceID, key.Version, "preview")
	data, status, err := sourceTransformerRequest(c, "POST", path, body, nil)
	if err != nil {
		if status == 401 || status == 403 {
			if kind, _ := asMap(body["data"])["kind"].(string); kind == "package" {
				return nil, fmt.Errorf("%w -- running on a package (a real response) also needs the borrowers.read permission", err)
			}
		}
		return nil, err
	}
	var res map[string]any
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("decode preview result: %w", err)
	}
	if ok, _ := res["success"].(bool); !ok {
		msg, _ := res["error"].(string)
		fmt.Fprintf(stderr, "# preview failed: %s\n", msg)
		return data, &ExitCodeError{Code: 1, Err: errors.New("the transformer failed on this response (see .error)")}
	}
	return data, nil
}

func deleteSourceTransformer(c *client.Client, key transformerKey, stderr io.Writer) error {
	path := sourceTransformersPath(key.SourceID, key.Version, key.Alias)
	_, _, err := sourceTransformerRequest(c, "DELETE", path, nil, func(status int, env serverErrorEnvelope) error {
		if sub, _ := env.Details["errorSubCode"].(string); sub == "SOURCE_TRANSFORMER_IN_USE" {
			usages := asSlice(env.Details["usages"])
			fmt.Fprintf(stderr, "# transformer %s/%s/%s is selected by %d node(s):\n", key.SourceID, key.Version, key.Alias, len(usages))
			renderTransformerUsages(stderr, usages)
			return fmt.Errorf("transformer %s/%s/%s NOT deleted: remove it from sourcesConfig[].transformers of the node(s) above first "+
				"(their runs would publish null for it)", key.SourceID, key.Version, key.Alias)
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "Deleted transformer %s/%s/%s.\n", key.SourceID, key.Version, key.Alias)
	return nil
}

// splitTransformerCode turns a DTO into a spec whose code lives in codeFile: the code is
// written to codePath and the DTO gets `codeFile` instead of `code`.
func splitTransformerCode(dto json.RawMessage, codePath string) (json.RawMessage, error) {
	var m map[string]any
	if err := json.Unmarshal(dto, &m); err != nil {
		return nil, fmt.Errorf("decode transformer: %w", err)
	}
	code, _ := m["code"].(string)
	if err := os.WriteFile(codePath, []byte(code), 0o644); err != nil {
		return nil, fmt.Errorf("write --code-file %q: %w", codePath, err)
	}
	delete(m, "code")
	m["codeFile"] = codePath
	return json.Marshal(m)
}

const transformerHelpContract = `A transformer is Python YOUR tenant writes against ONE source (sourceId + version) that
turns that source's response into whatever the workflow needs: values, objects or lists
of objects. It is keyed by (sourceId, version, alias); custom sources are always v1.

Code contract. The code sees:
  data        the source's flat variables (custom source: its body)
  sourceData  the structured response (raw custom source: its body)
  meta        {sourceId, version, requestedAt, requestId, testCaseId}
and must assign a dict to 'output':
  output = {"score": data["score"], "deudas": [d for d in sourceData["data"]["deudas"] if d["vencida"]]}
Sandbox: no os/sys/print/open, no pandas/numpy, 30 s per run, 256 KiB output.

Workflow use. On an altdata-enrichment node, select it per source:
  "sourcesConfig": [{"sourceId": "ECU-PUB-0002", "version": "v1", "transformers": ["riesgo_kyc"]}]
and read it downstream as task_outputs.<node>.transformed.<sourceId>.<alias>.<field>
(the original response stays at task_outputs.<node>.<sourceId>...). A failing or missing
transformer publishes null plus a WARNING notice; it never fails the node.

EDITS ARE LIVE: every workflow that selects a transformer runs the saved code on its next
execution. The server runs the saved tests on every save and refuses it while one fails.`

const transformerSpecHelp = `Spec file (JSON; what 'get' prints, so get > edit > apply round-trips):

  {
    "sourceId": "ECU-PUB-0002",          // or --source-id
    "sourceVersion": "v1",               // or "version", or --version
    "alias": "riesgo_kyc",               // or --alias; ^[a-z][a-z0-9_]{0,63}$
    "name": "Riesgo KYC",
    "description": "optional",
    "codeFile": "riesgo_kyc.py",         // or "code": "...", relative to the spec file
    "fields": [
      {"name": "score", "type": "integer"},
      {"name": "vencidas", "type": "list", "fields": [{"name": "monto", "type": "number"}]}
    ],
    "tests": [
      {"name": "con deuda",
       "data": {"kind": "testCase", "ref": "tenant:con-deuda"},
       "check": {"mode": "fields", "expected": {"score": 712, "vencidas.0.monto": 150.5}}}
    ]
  }

Field types: string number integer boolean date object list (nested fields only on
object/list, max depth 5). Test data.kind: testCase (ref = test-case name), example (ref
= documentation example id), inline (content = the pasted response). check.mode:
whole_output (expected = the whole output), fields (expected = dotted path -> value),
types_only (passes when the code runs and the output matches the declared fields).
Max 50 tests, unique names. Keys the DTO adds (id, reference, createdAt, ...) are ignored.`

func makeWfv2SourcesGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "sources",
		Short: "Per-source authoring helpers (transformers)",
		Long: `Per-source authoring helpers under /v2/workflows/sources.

  transformers   tenant Python that reshapes one source's response for workflows

For the source catalog itself use 'workflows-v2 sources-status' and 'altdata describe'.`,
	}
	group.AddCommand(makeSourceTransformersGroupCmd())
	return group
}

func makeSourceTransformersGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:     "transformers",
		Aliases: []string{"transformer"},
		Short:   "Manage source transformers (tenant code that reshapes a source's response)",
		Long:    transformerHelpContract + "\n\n" + transformerSpecHelp,
	}
	group.AddCommand(
		makeSourceTransformersListCmd(),
		makeSourceTransformersGetCmd(),
		makeSourceTransformersApplyCmd(),
		makeSourceTransformersDeleteCmd(),
		makeSourceTransformersPreviewCmd(),
		makeSourceTransformersTestCmd(),
		makeSourceTransformersUsagesCmd(),
	)
	return group
}

func makeSourceTransformersListCmd() *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "list <sourceId>",
		Short: "List the tenant's transformers of a source",
		Example: `  altscore workflows-v2 sources transformers list ECU-PUB-0002
  altscore workflows-v2 sources transformers list ECU-PUB-0002 --version v1 | jq -r '.[] | "\(.alias) \(.reference)"'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := sourceTransformersPath(args[0])
			if version != "" {
				path += "?version=" + url.QueryEscape(version)
			}
			data, _, err := sourceTransformerRequest(c, "GET", path, nil, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "only this source version")
	return cmd
}

func makeSourceTransformersGetCmd() *cobra.Command {
	var codeFile string
	cmd := &cobra.Command{
		Use:   "get <sourceId> <version> <alias>",
		Short: "Print one transformer (the output is a valid spec for 'apply')",
		Long: `Print one transformer. The output is a valid spec file for 'apply', 'test' and
'preview', so the edit loop is:

  altscore workflows-v2 sources transformers get ECU-PUB-0002 v1 riesgo_kyc > riesgo_kyc.json
  # edit riesgo_kyc.json
  altscore workflows-v2 sources transformers test  --file riesgo_kyc.json
  altscore workflows-v2 sources transformers apply --file riesgo_kyc.json

--code-file writes the code to its own .py file and prints "codeFile" instead of "code".
codeFile is resolved relative to the spec file, so keep both in the same directory.`,
		Example: `  altscore workflows-v2 sources transformers get ECU-PUB-0002 v1 riesgo_kyc
  altscore workflows-v2 sources transformers get ECU-PUB-0002 v1 riesgo_kyc --code-file riesgo_kyc.py > riesgo_kyc.json`,
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, _, err := sourceTransformerRequest(c, "GET", sourceTransformersPath(args[0], args[1], args[2]), nil, nil)
			if err != nil {
				return err
			}
			if codeFile != "" {
				if data, err = splitTransformerCode(data, codeFile); err != nil {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "# code written to %s\n", codeFile)
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&codeFile, "code-file", "", "write the code to this .py file and print codeFile instead of code")
	return cmd
}

func addTransformerKeyFlags(cmd *cobra.Command, key *transformerKey, withAlias bool) {
	cmd.Flags().StringVar(&key.SourceID, "source-id", "", "source id (else the spec's sourceId)")
	cmd.Flags().StringVar(&key.Version, "version", "", "source version (else the spec's sourceVersion; custom sources are v1)")
	if withAlias {
		cmd.Flags().StringVar(&key.Alias, "alias", "", "transformer alias (else the spec's alias)")
	}
}

func makeSourceTransformersApplyCmd() *cobra.Command {
	var file string
	var flags transformerKey
	cmd := &cobra.Command{
		Use:   "apply --file <spec.json>",
		Short: "Create or replace a transformer from a spec file (LIVE on save)",
		Long: `Create or replace a transformer (PUT, an upsert keyed by sourceId/version/alias).

The server runs the spec's tests first and refuses the save while any fails: the
per-test report is printed on stderr and the command exits non-zero, nothing saved.
A successful save is LIVE: every workflow that selects the transformer runs the new
code on its next execution. Run 'test' first to iterate without saving.

` + transformerSpecHelp,
		Example: `  altscore workflows-v2 sources transformers apply --file riesgo_kyc.json
  altscore workflows-v2 sources transformers apply --file spec.json --source-id ECU-PUB-0002 --version v1 --alias riesgo_kyc`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" {
				return fmt.Errorf("--file is required (a JSON spec; '-' reads stdin)")
			}
			spec, err := readTransformerSpec(file, cmd.InOrStdin())
			if err != nil {
				return err
			}
			key, err := resolveTransformerKey(spec, flags, true)
			if err != nil {
				return err
			}
			body, err := spec.putBody()
			if err != nil {
				return err
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, err := applySourceTransformer(c, key, body, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "# saved %s/%s/%s; reference it as transformed.%s.%s.<field>\n",
				key.SourceID, key.Version, key.Alias, key.SourceID, key.Alias)
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "transformer spec (JSON; '-' reads stdin)")
	addTransformerKeyFlags(cmd, &flags, true)
	return cmd
}

func makeSourceTransformersTestCmd() *cobra.Command {
	var file string
	var flags transformerKey
	cmd := &cobra.Command{
		Use:   "test --file <spec.json>",
		Short: "Run a spec's tests against its code without saving",
		Long: `Run the tests in a spec file against the code in the same spec (POST run-tests).
Nothing is saved. The report JSON goes to stdout, a per-test summary to stderr, and the
command exits non-zero when any test fails -- the same verdict 'apply' would reach.`,
		Example: `  altscore workflows-v2 sources transformers test --file riesgo_kyc.json
  altscore workflows-v2 sources transformers test --file riesgo_kyc.json | jq '.results[] | select(.passed | not)'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" {
				return fmt.Errorf("--file is required (a JSON spec; '-' reads stdin)")
			}
			spec, err := readTransformerSpec(file, cmd.InOrStdin())
			if err != nil {
				return err
			}
			key, err := resolveTransformerKey(spec, flags, false)
			if err != nil {
				return err
			}
			body, err := spec.runTestsBody()
			if err != nil {
				return err
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, runErr := runSourceTransformerTests(c, key, body, cmd.ErrOrStderr())
			if data != nil {
				if err := output.RawJSON(data); err != nil {
					return err
				}
			}
			return runErr
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "transformer spec (JSON; '-' reads stdin)")
	addTransformerKeyFlags(cmd, &flags, false)
	return cmd
}

type transformerPreviewData struct {
	test     string
	testCase string
	example  string
	inline   string
	pkg      string
}

func (d transformerPreviewData) build(spec *transformerSpec) (map[string]any, error) {
	set := 0
	for _, v := range []string{d.test, d.testCase, d.example, d.inline, d.pkg} {
		if v != "" {
			set++
		}
	}
	if set != 1 {
		return nil, fmt.Errorf("pick exactly one response to run on: --test, --test-case, --example, --inline or --package")
	}
	switch {
	case d.test != "":
		if spec == nil {
			return nil, fmt.Errorf("--test reads a test of the spec: pass --file")
		}
		return spec.testData(d.test)
	case d.testCase != "":
		return map[string]any{"kind": "testCase", "ref": d.testCase}, nil
	case d.example != "":
		return map[string]any{"kind": "example", "ref": d.example}, nil
	case d.pkg != "":
		return map[string]any{"kind": "package", "ref": d.pkg}, nil
	}
	raw, err := os.ReadFile(d.inline)
	if err != nil {
		return nil, fmt.Errorf("cannot read --inline file %q: %w", d.inline, err)
	}
	var content any
	if err := json.Unmarshal(raw, &content); err != nil {
		return nil, fmt.Errorf("invalid JSON in --inline file %s: %w", d.inline, err)
	}
	return map[string]any{"kind": "inline", "content": content}, nil
}

func makeSourceTransformersPreviewCmd() *cobra.Command {
	var file, codeFile string
	var flags transformerKey
	var data transformerPreviewData
	cmd := &cobra.Command{
		Use:   "preview (--file <spec.json> | --code-file <code.py>) <response flag>",
		Short: "Run code on one response without saving anything",
		Long: `Run transformer code (saved or not) on ONE response and print
{success, durationMs, output} or {success: false, durationMs, error}. Nothing is saved.
Exits non-zero when the code fails.

The code (and declared fields) come from --file, or from --code-file with
--source-id/--version. Pick exactly one response:
  --test <name>        the data of that test in the spec file
  --test-case <name>   a tenant test case ('tenant:' prefix optional)
  --example <id>       an AltScore documentation example
  --inline <file.json> a pasted response (the envelope with data/sourceData; a raw custom
                       source's bare body)
  --package <id>       a real package of this source (also needs borrowers.read; never
                       allowed in saved tests)`,
		Example: `  altscore workflows-v2 sources transformers preview --file riesgo_kyc.json --test "con deuda"
  altscore workflows-v2 sources transformers preview --code-file riesgo_kyc.py --source-id ECU-PUB-0002 --version v1 --inline response.json
  altscore workflows-v2 sources transformers preview --file riesgo_kyc.json --test-case con-deuda | jq .output`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if (file == "") == (codeFile == "") {
				return fmt.Errorf("pass exactly one of --file (a spec) or --code-file (a .py file)")
			}
			var spec *transformerSpec
			if file != "" {
				s, err := readTransformerSpec(file, cmd.InOrStdin())
				if err != nil {
					return err
				}
				spec = s
			} else {
				code, err := os.ReadFile(codeFile)
				if err != nil {
					return fmt.Errorf("cannot read --code-file %q: %w", codeFile, err)
				}
				spec = &transformerSpec{Code: string(code)}
			}
			key, err := resolveTransformerKey(spec, flags, false)
			if err != nil {
				return err
			}
			if err := spec.requireCode(); err != nil {
				return err
			}
			if file == "" && data.test != "" {
				return fmt.Errorf("--test reads a test of the spec: pass --file")
			}
			d, err := data.build(spec)
			if err != nil {
				return err
			}
			body := map[string]any{"code": spec.Code, "data": d}
			if len(spec.Fields) > 0 {
				body["fields"] = spec.Fields
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			res, runErr := previewSourceTransformer(c, key, body, cmd.ErrOrStderr())
			if res != nil {
				if err := output.RawJSON(res); err != nil {
					return err
				}
			}
			return runErr
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "transformer spec (JSON; '-' reads stdin)")
	cmd.Flags().StringVar(&codeFile, "code-file", "", "a .py file with the code (instead of --file)")
	addTransformerKeyFlags(cmd, &flags, false)
	cmd.Flags().StringVar(&data.test, "test", "", "run on the data of this test of the spec")
	cmd.Flags().StringVar(&data.testCase, "test-case", "", "run on this tenant test case")
	cmd.Flags().StringVar(&data.example, "example", "", "run on this AltScore documentation example id")
	cmd.Flags().StringVar(&data.inline, "inline", "", "run on the JSON response in this file")
	cmd.Flags().StringVar(&data.pkg, "package", "", "run on this real package id (needs borrowers.read)")
	return cmd
}

func makeSourceTransformersDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <sourceId> <version> <alias>",
		Short: "Delete a transformer (refused while a node selects it)",
		Long: `Delete a transformer. Refused (409) while the latest version of any node still selects
it; the nodes are listed on stderr. Remove the alias from their
sourcesConfig[].transformers first.`,
		Example: `  altscore workflows-v2 sources transformers delete ECU-PUB-0002 v1 riesgo_kyc`,
		Args:    cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := transformerKey{SourceID: args[0], Version: args[1], Alias: args[2]}
			c, err := loadClient()
			if err != nil {
				return err
			}
			return deleteSourceTransformer(c, key, cmd.ErrOrStderr())
		},
	}
}

func makeSourceTransformersUsagesCmd() *cobra.Command {
	var version, alias string
	cmd := &cobra.Command{
		Use:   "usages <sourceId>",
		Short: "Which nodes select transformers of a source",
		Long: `List the latest task versions whose altdata-enrichment node selects transformers of
this source: [{taskAlias, taskLabel, taskVersion, sourceVersion, transformers}].`,
		Example: `  altscore workflows-v2 sources transformers usages ECU-PUB-0002
  altscore workflows-v2 sources transformers usages ECU-PUB-0002 --version v1 --alias riesgo_kyc`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			q := url.Values{}
			if version != "" {
				q.Set("version", version)
			}
			if alias != "" {
				q.Set("alias", alias)
			}
			path := sourceTransformersPath(args[0], "usages")
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			data, _, err := sourceTransformerRequest(c, "GET", path, nil, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "only this source version")
	cmd.Flags().StringVar(&alias, "alias", "", "only nodes selecting this transformer")
	return cmd
}
