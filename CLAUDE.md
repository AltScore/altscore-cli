# CLAUDE.md - AltScore CLI

## Commands

- Build: `go build -buildvcs=false -o altscore .`
- Run without building: `go run . <args>`
- Run tests: `go test ./...`
- Run single test: `go test ./cmd -run TestName`
- Check compilation: `go build -buildvcs=false ./...`

## Project Structure

This is a subsystem map, not a full tree. The workflows-v2 files are most of the source, and the `workflows_v2_apply*.go` stage files are the largest share.

```
altscore-cli/
├── main.go
├── cmd/
│   ├── root.go                            # registerResources(), rootCmd wiring
│   ├── resource.go                        # ResourceDef + registerResource() generic CRUD
│   ├── workflows.go                       # v1 group: execute, execute-by-alias, input-schema-guide, update-schema; ResourceDef Name:"workflows" in root.go
│   ├── workflows_v2.go                    # every wfv2 subcommand except the 7 graph edits, apply, lint, import and diff
│   ├── workflows_v2_apply.go              # makeWfv2ApplyCmd: flags + RunE (parse -> target -> assemble -> POST /v2/workflows/apply)
│   ├── workflows_v2_apply_spec.go         # composeSpec, detectLegacySpecShape, per-node helpers (localRef, edgeEndpoints)
│   ├── workflows_v2_apply_target.go       # findWorkflowByAlias, slugifyWorkflowLabel
│   ├── workflows_v2_apply_assemble.go     # composeWorkflowBody, applyAutoEndDefaults, htmlSections
│   ├── workflows_v2_apply_refs.go         # ref rewriters, the residual-ref safety net, topologicalTaskOrder
│   ├── workflows_v2_apply_preflight_tasks.go # preflightTasks + the offline lints it runs
│   ├── workflows_v2_http_multipart.go     # http `multipart` tree + `documents`: template fields, ref rewrite, {{item}} scope, offline mirror of BC's rules
│   ├── workflows_v2_apply_vocab.go        # compiled-in vocabularies + live fallback (task types, categories, rel kinds, inputSchema types)
│   ├── workflows_v2_apply_rescope.go      # reconcileEntityScopes
│   ├── workflows_v2_apply_util.go         # camelToSnake, humanizeKey, isServerAlias, sortedKeys, ...
│   ├── workflows_v2_apply_server.go       # POST /v2/workflows/apply: flat-spec builder, request, result rendering
│   ├── workflows_v2_apply_diff.go         # --diff renderer
│   ├── workflows_v2_apply_enforce_type.go # enforceType stamping on new custom variables, carry-forward on live ones
│   ├── workflows_v2_diff.go               # `diff <a> <b>`: two EXISTING versions (task bodies, entity pins, specRef census); not `apply --diff`
│   ├── workflows_v2_post_processing.go    # `batch-policy get|set`, `post-processing candidates|create-template|row-fields`, `batch post-process`, publish `warnings` on stderr
│   ├── workflows_v2_spreadsheet_template.go # `spreadsheet upload-template`: .xlsx -> {objectName, fileLabel} for template mode
│   ├── workflows_v2_spreadsheet_builder.go # offline mirror of BC's spreadsheet-builder publish rules (SPREADSHEET_BUILDER_INVALID) + batch-results checks, called by preflightTasks
│   ├── workflows_v2_source_transformers.go # `sources transformers list|get|apply|delete|preview|test|usages` (/v2/workflows/sources/{id}/transformers)
│   ├── workflows_v2_pins.go               # `pins`: config.entityPins of one version, and the pin comparison `diff` uses
│   ├── workflows_v2_attachment_slots.go   # `attachment-slots`: an End node's PDF attachment slots (POST /v2/workflows/attachment-slots)
│   ├── workflows_v2_import.go             # makeWfv2ImportCmd + the findings it reports
│   ├── workflows_v2_findings.go           # shared finding partition/render (apply + import)
│   ├── workflows_v2_validation.go         # composeCapture + validation finding types shared by apply, lint and import
│   ├── workflows_v2_validate.go           # local spec validation + makeWfv2LintCmd
│   ├── workflows_v2_readability.go        # lint's handoff readability advisories
│   ├── workflows_v2_vocabulary_cache.go   # 24h disk cache of the meta vocabulary sections (fetchMetaSection)
│   ├── workflows_v2_normalize.go          # normalization + autodefaults
│   ├── workflows_v2_layout.go             # auto graph layout
│   ├── workflows_v2_export_apply_spec.go  # live workflow -> apply spec
│   ├── workflows_v2_helpers.go            # the 7 graph-edit subcommands (add/remove-node, add/remove-edge,
│   │                                      #   set/unset-variable, set-mapping) + mutateAndAutosaveV2
│   ├── tasks_v2.go                        # tasks-v2 group (/v2/tasks)
│   ├── executions.go  altdata.go  analytics.go  decisions.go
│   ├── credit_decisioning.go  credit_accounts.go  payment_orders.go  dpas.go
│   ├── entity_versions.go                 # ResourceDef.Versioned: versions / get-version + help for the 4 decisioning entities
│   ├── evaluators.go  external_source_configs.go  data_models.go  schemas.go
│   ├── workflow_tasks.go  task_tests.go  tools.go
│   ├── login.go  refresh_token.go  profiles.go  config.go  env.go
│   ├── packages.go  skill.go  source_test_cases.go
│   ├── tenant_data_explorer.go            # `tenant-data-explorer`: "Explorar mis datos" (beta) over /v1/tenant-data-explorer + its /v1/exports source
│   ├── feedback.go                        # `feedback`: files an HQ triage ticket via BC POST /v1/support/tickets (the Hub bug widget's route; staff tokens only)
│   └── api.go  help.go  update.go  update_check.go  version.go
├── internal/
│   ├── client/{client,auth,urls}.go       # HTTP client, OAuth2, env base URLs
│   ├── config/config.go                   # TOML (~/.config/altscore/config.toml)
│   ├── output/output.go                   # JSON to stdout
│   ├── version/version.go                 # feeds rootCmd's Version field in cmd/root.go
│   └── skill/                             # go:embed of the Claude Code skill + install/refresh (cmd/skill.go)
│       └── assets/altscore-cli/
│           ├── SKILL.md
│           └── references/                # 15 files incl. workflows-v2.md, workflows-v1.md
└── .claude/skills/altscore-cli -> ../../internal/skill/assets/altscore-cli   # symlink: repo-local loading
```

The skill is edited under `internal/skill/assets/altscore-cli/` and ships inside the binary; `altscore skill install` writes it to `~/.claude/skills/altscore-cli` with a marker, and `altscore update` (or the first command after an update) refreshes a managed install. Never edit `~/.claude/skills/altscore-cli` directly.

## workflows-v2 (the CLI's largest surface)

A ResourceDef group (`cmd/root.go`, `Name: "workflows-v2"`, `BasePath: /v2/workflows`, `BodyValidator: validateWorkflowV2Body`) extended with hand-written subcommands, added by the `wfv2Group.AddCommand` calls in `registerResources()` (`cmd/root.go`).

| Group | Commands |
| --- | --- |
| Authoring | `apply` (alias `compose`), `diff`, `lint`, `import`, `export`, `duplicate` |
| Graph edits (the 7 helpers) | `add-node`, `remove-node`, `add-edge`, `remove-edge`, `set-variable`, `unset-variable`, `set-mapping` |
| Mapping endpoints | `update-mapping`, `resolve-mappings` |
| Lifecycle | `publish`, `create-draft`, `revert`, `archive`, `restore`, `set-visibility`, `legacy-redirect` (get/set), `attachments-retention`, `versions`, `get-version`, `pins` |
| Locking | `lock` (group), `autosave` |
| Execution | `execute`, `execute-by-alias`, `execute-batch`, `execute-batch-by-alias`, `batch` (incl. `post-process`), `batch-policy`, `post-processing`, `executions`, `download`, `schedule` |
| Spreadsheet-builder | `spreadsheet upload-template` |
| Introspection | `schema-guide`, `sources-status`, `external-sources-status`, `ai`, `attachment-slots` |
| Source transformers | `sources transformers` (list, get, apply, delete, preview, test, usages) |

Each of the 7 graph-edit helpers wraps lock + fetch + mutate + autosave + release, via `mutateAndAutosaveV2` in `cmd/workflows_v2_helpers.go`. The two mapping endpoints do not: `makeWfv2UpdateMappingCmd` and `makeWfv2ResolveMappingsCmd` live in `cmd/workflows_v2.go` and are single bare calls (PUT `/v2/workflows/{id}/update_mapping_workflow`, GET `/v2/workflows/{id}/resolve-mappings`) with no lock and no autosave.

`tasks-v2` is a separate top-level group (`cmd/tasks_v2.go`, registered by `registerTasksV2(rootCmd)` in `cmd/root.go`) for `/v2/tasks`: `list`, `get`, `create`, `create-version`, `delete`.

### Non-negotiables

- `apply` and `compose` are one command (`cmd/workflows_v2_apply.go`, `Aliases: []string{"compose"}`). Never hand-roll `altscore api POST /v2/workflows`: that bypasses validation, normalization, auto-layout and lock handling.
- Spec shape is a flat `nodes[]` plus `edges[]`. The legacy two-bucket `tasks[]` + `extraNodes[]` shape was removed and is caught by `detectLegacySpecShape()`; it used to silently strip or half-apply `inputMappings` / `endConfig` / `htmlSections`.
- `schema-guide [section] [type]` fetches `/v1/meta/workflows-v2-schema` live from the backend and is the authoritative shape reference. With no argument it prints the server's INDEX (every section with a one-line summary and token cost). `schema-guide tasks <type>` narrows to one task type; `--full` prints the whole guide (~50k tokens). The CLI itself also fetches `conditionOperators` (`cmd/workflows_v2_normalize.go`) plus `taskTypes`, `workflowCategories`, `relationshipKinds` and `inputSchemaTypes` (`cmd/workflows_v2_apply_vocab.go`). Run the section, do not guess field names from docs.
- `execute --test` injects the literal `test` tag so borrower-central marks the run `is_test=true` (non-billable, hidden from metrics and default lists). Side effects still run: it is NOT a dry run. Matching is on the exact `test` element, so `parity-test` does not trigger it. `--test-task-id` is a different thing: it tests one node in isolation. For a real preview use `apply --dry-run` or `--diff`.
- Local validate (`preflightTasks` and the normalizers) runs before the request; the server oracle runs inside `POST /v2/workflows/apply` before any write. Anything catchable locally belongs in the local pass, never after the request.
- Every v2 node, `start` and `end` included, gets a backing `/v2/tasks` record and is referenced by alias: the runtime rejects a node without a task reference. The split loop in `cmd/workflows_v2_apply.go` (`type=="start" -> ExtraNodes; everything else -> Tasks`) only decides which assembly loop builds the body; the ExtraNodes loop mints a trivial `{label, type}` task for start unless the spec supplies `taskAlias`. PDF generation is `endConfig.pdfConfig` on the end node, not a task type.

### How `apply` works

Read this before touching the `cmd/workflows_v2_apply*.go` files. `makeWfv2ApplyCmd` (`cmd/workflows_v2_apply.go`) runs ONE pipeline; `--dry-run` and `--diff` leave it before the first write. Function names below are the anchors to grep for.

1. **Parse.** `composeSpec` (typed), `detectLegacySpecShape`, then the `nodes[]` split above.
2. **Target.** `spec.alias`, else the label slug via `slugifyWorkflowLabel` with a WARNING on stderr. A relabel without an alias creates a second workflow; a future release requires the field. `findWorkflowByAlias` prefers ACTIVE, else the latest DRAFT.
3. **`stampEnforceTypeOnNewVariables`.** A new typed custom variable gets `enforceType: true`; a live one carries its live value forward (autosave sends `customVariables` wholesale, so a silent spec used to strip it).
4. **Assemble, posting nothing, exactly once.** `composeWorkflowBody`: `preflightTasks` (offline structural checks), per-type `normalizeTaskBody` (memoized live lookups: sources, entities by code, latest child workflow), `applyAutoEndDefaults` (off with `--no-auto-defaults`), `topologicalTaskOrder`, `rewriteTaskRefs` per task with the identity map, `autoLayoutNodes` (off with `--no-layout`). Each task body is recorded in `composeCapture` with a substitution closure. compose mutates the spec, so both paths below reuse this one assembly.
5. **Server-side apply (`cmd/workflows_v2_apply_server.go`).** `buildFlatSpecForServer` rebuilds the flat spec from the assembled graph plus the captured bodies (refs kept, canonical `task_outputs.<ref>` form, server-assigned keys stripped); a spec with an explicit node `alias` is refused here, before any request, with the `taskAlias` hint. `applyViaServer` sends it ONCE to `POST /v2/workflows/apply` (`dryRun` for `--dry-run` and `--diff`, `publish` only when `--publish`, `forceLock` for `--force-lock`). Borrower Central resolves every ref to a task alias before writing, validates with the oracle publish uses, creates or version-bumps tasks by `(workflowAlias, specRef)`, and creates / drafts+autosaves / publishes under its own lock, all-or-nothing. The response's `tasks[]` says what happened per ref (created / bumped / unchanged / referenced, dropped fields); `finishServerApply` renders it. A 400/422 prints the server's findings via `describeServerApplyError` and creates nothing. A backend without the endpoint (404/405 with no `APPLY_*` subcode) is an error naming v0.34.x as the last release that carried a client-side pipeline; there is no fallback.
6. **After.** `reconcileEntityScopes` stamps referenced decisioning entities (off with `--skip-rescope`). It is the one write the CLI still makes itself. Fields the server dropped come back per task in the apply response.

**Refs.** A spec-local `ref` becomes a server alias. Two rewrite layers, split by grammar, run once during assembly with the identity map; the server performs the real ref-to-alias substitution:
- The typed allowlist, `rewriteRefsInTaskTemplates` and `rewriteRefsInMappings`, handles what only a typed case can: a bare `<ref>.<field>` head, a bare `{{token}}` expanded through `inputMappings`, an unknown head rejected as a typo. A new task type that uses the BARE form needs a case there and in `templateDependencyRefs`.
- The generic pass, `rewriteTaskOutputsRefsDeep`, handles the unambiguous long form `task_outputs.<ref>` in every non-prose string and map key of a body (prose is `residualSpecRefExcludedFields`); `deepTaskOutputsRefs` feeds `topologicalTaskOrder` the same surface. A new field that uses the long form needs no CLI change.
- `validateNoResidualSpecRefs` is the safety net for bare identifiers. An embedded residual after the generic pass is a bug in that pass, not a missing allowlist entry.
- Every task carries `specRef` and `workflowAlias`; Borrower Central's stable-alias path version-bumps a match instead of minting a new alias. A ref removed from the spec orphans its task (there is no per-version delete).

**`--diff`.** The `dryRun` plan carries real aliases for every node (existing tasks keep theirs), so `diffWorkflow` matches nodes by alias (`nodeAliasKey`) and a relabel is `~`, never `-`/`+`. Known gap: a spec that pins `status: DRAFT` diffs dirty against an ACTIVE workflow even though the update path publishes regardless.

**Vocabularies.** Task types, condition operators, categories, relationship kinds and inputSchema types are compiled-in mirrors consulted first. On a miss the live section comes through `fetchMetaSection` (24h disk cache under the config dir, keyed by backend URL; a failed fetch is never cached). Live-known: warn and accept. Live-unknown: reject. Unreachable: warn and proceed, EXCEPT condition operators, which stay strict because the backend evaluates an unknown operator to False silently.

**Locks.** apply's lock lives only for the request (the server acquires and releases it); a 409 names the holder and `--force-lock` becomes the request's `forceLock`. The 7 graph-edit helpers still take the lock themselves (`acquireWfv2Lock` / `releaseWfv2Lock` in `mutateAndAutosaveV2`). Publish carries the lock token, because the backend's guard is token-strict.

## Architecture

The CLI uses a generic resource builder pattern. `ResourceDef` in `cmd/resource.go` defines a REST resource (name, path, actions, schemas) and `registerResource()` generates Cobra subcommands for each action (list, get, create, update, delete).

There are TWO registration mechanisms and `cmd/root.go` shows only one of them, so grepping root.go for a command name can come up empty even though the command exists.

Mechanism 1, via root.go. `func init()` in `cmd/root.go` sets rootCmd's persistent flags, adds `schema` / `tools` / `skill` / `version` / `feedback` directly, then calls `registerResources()`, which holds every ResourceDef plus:
- ResourceDefs that live in their own file: `cmd/external_source_configs.go:17`, wired via `registerExternalSourceConfigs()`.
- Non-CRUD groups built in their own file and only added from root: `registerTasksV2(rootCmd)`, `makeCreditAccountsGroupCmd()`, `makePaymentOrdersGroupCmd("payment-orders")` / `("disbursements")`, `makeDpasGroupCmd()`, `makeAnalyticsGroupCmd()`, `makeTenantDataExplorerGroupCmd()`, `makeDecisionsGroupCmd()`. `registerSourceTestCases()` also lives in its own file but is a `registerResource` group with extra content commands.

Mechanism 2, invisible from root.go. 10 files self-register their command from their own `func init()` and are never named in root.go: api.go, altdata.go, config.go, env.go, help.go, login.go, profiles.go, refresh_token.go, update.go, update_check.go. The command name is not always the basename: help.go registers `topics` (cobra supplies `help` itself), update_check.go registers the hidden `__update-check`, refresh_token.go registers `refresh-token`. Not every `func init()` registers a command (`workflows_v2_diacritics.go` builds a word table); the 10 listed are the non-root files whose init calls `rootCmd.AddCommand`.

### Adding a new resource

1. Add a `registerResource(ResourceDef{...})` call inside `registerResources()` in `cmd/root.go`
2. Fill in `CreateSchema`, `UpdateSchema`, `ResponseSchema`, `FilterHelp` from the API docs
3. Set the behavioral fields: `HasTestMode`, `HasTestFilter`, `WorkflowAlias`, `BodyValidator`, `Versioned` (only an entity BC versions on every save and serves at `{id}/versions`)
4. Build and test with `--help`

`WorkflowAlias` is load-bearing. Its declaration comment in `cmd/resource.go` says it plainly: without it "the entity will not appear in the workflow builder's pickers".

### Key design rules

- **JSON to stdout only.** Status messages, errors, and verbose output go to stderr.
- **Raw JSON for generic CRUD, typed structs for workflows-v2.** `registerResource` bodies are `json.RawMessage` passed through as-is. This does NOT hold for workflows-v2: `composeSpec` (`cmd/workflows_v2_apply_spec.go`) is the typed apply spec, alongside `composeCapture` / `validationFinding` / `validationResponse` (`cmd/workflows_v2_validation.go`). Adding an apply field means editing `composeSpec`, not passing extra raw JSON. `Description *string` is a pointer on purpose: explicit `""` blanks the description, an omitted field leaves it untouched.
- **Schemas are documentation only.** They appear in `--help` text, not used for validation.
- **Auto token refresh.** On HTTP 401 the client re-authenticates and retries once.

## Code Style

- **Naming**: Go standard -- `camelCase` unexported, `PascalCase` exported
- **Imports**: Group by standard library, then third-party (`github.com/...`), then local (`internal/...`)
- **Errors**: Return `fmt.Errorf(...)` with context; Cobra handles printing
- **No external test frameworks.** Use stdlib `testing` package only.
- **CLI framework**: Cobra. Use `RunE` (not `Run`) so errors propagate.

## Skills and MCPs

`setup-skills` (`AltScore/engineering-tools`) installs a set of skills and MCPs for every engineer.
Evaluate them at the start of a task and use the ones it calls for.

- `regressions` before shipping a behaviour change.
- What a person reads (help text, error messages on stderr, the workflows-v2 spreadsheet template) is
  an interface too: `impeccable` (`clarify`) reviews its wording, `ui-workflow` and
  `frontend-design` its layout. JSON on stdout stays exactly as it is.
