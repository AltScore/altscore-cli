---
name: altscore-cli
description: "Interact with the AltScore Borrower Central API using the altscore CLI. Use when the user needs to create, read, update, or delete borrowers, identities, documents, deals, or query executions and packages. Also use when they want to author, change or MIGRATE a workflow -- 'migrate this off the legacy engine', 'port this workflow to v2', 'move <tenant> to the new repo' all start here. Also use for raw API calls and profile management."
user-invocable: false
allowed-tools: Bash, Read, Grep, Glob
---

# AltScore CLI -- Agent Reference

You have access to the `altscore` CLI for interacting with the AltScore Borrower Central API. All commands output JSON to stdout and status messages to stderr. Pipe to `jq` for field extraction.

This file is the entry point. It covers setup, the command model, the traps that cause silent failures, and an index of detailed references. **Load a reference file only when the task needs it** (see [Reference index](#reference-index)).

## Prerequisites

Verify `altscore` is installed:

```bash
which altscore
```

If not found, install it:

```bash
gh release download --repo AltScore/altscore-cli --pattern "altscore-$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m | sed 's/x86_64/amd64/' | sed 's/aarch64/arm64/')" --output /usr/local/bin/altscore --clobber
chmod +x /usr/local/bin/altscore
```

Update in place with `altscore update` (downloads the latest release, verifies SHA-256, swaps the binary; set `GITHUB_TOKEN` if the repo is private).

This skill ships inside the binary. `altscore skill status` says whether the copy you are reading is the one embedded in the installed CLI; if it is not, `altscore skill install` refreshes it (a managed install is also refreshed by `altscore update`). A hand-copied skill directory is left alone unless you pass `--force`.

## Authentication

The CLI must be logged in before use. Check with `altscore config`. If no profile exists, log in interactively (requires a terminal) with `altscore login --profile <alias>`: it asks only for the client id and secret, reads the tenant from the API, and targets production unless `--environment staging|sandbox` is passed. Tokens auto-refresh on 401 — no manual refresh needed.

**Exporting credentials for the Python SDK** — `altscore env` prints raw secrets (client_secret, access token) to stdout. NEVER run it bare; ALWAYS pipe to a file:

```bash
altscore env > .env                       # current profile
altscore env --profile staging > .env.staging
```

Outputs `ALTSCORE_CLIENT_ID`, `ALTSCORE_CLIENT_SECRET`, `ALTSCORE_USER_TOKEN`, `ALTSCORE_ENVIRONMENT`, `ALTSCORE_TENANT` — the env vars the AltScore Python SDK reads.

## Command model

Every resource follows the same grammar and is self-documenting:

```bash
altscore <resource> <action> [<id>] [--flags]
altscore <resource> <action> --help        # body fields, response fields, filters, examples
```

Key patterns:

- **Body input**: `--body '{...}'` or pipe from stdin: `echo '{}' | altscore borrowers create`. Use `--body @file.json` for large specs. `altscore api GET|HEAD|OPTIONS` never reads stdin unless you pass `--body`, and `DELETE` only reads a pipe that starts sending within a second (`--body -` always reads stdin).
- **Filters**: `--filter key=value` (repeatable). Run `<resource> list --help` for valid filter keys.
- **Pagination**: `--per-page N --page N`
- **Profiles**: `--profile <name>` switches context; `altscore profiles list` shows all.
- **Verbose**: `--verbose` prints HTTP method, URL, status to stderr.
- **Raw API escape hatch** for uncovered endpoints: `altscore api GET /v1/borrowers/<id>/summary`, `altscore api POST /v1/path --body '{...}'`. Modules: `borrower_central` (default), `cms`, `altdata` (e.g. `--module cms`).

### Schema introspection

Before reading or writing an entity, query the schema registry for exact field names, types, required/optional, and aliases:

```bash
altscore schema                              # list all resources
altscore schema borrowers                    # create + update + response + filters
altscore schema borrowers --action create    # just create body fields
```

v2 workflow and task shapes are not in this registry: `altscore workflows-v2 schema-guide tasks <type>`.

### Test mode (UAT)

Most entities support `isTest` for UAT data in production. Test records are **excluded from list results by default**.

```bash
altscore borrowers list --include-tests           # include test records
altscore borrowers list --test-only               # only test records
altscore borrowers create --is-test --body '{...}'
altscore borrowers set-test <id> --enable         # mark as test (cascades to children)
altscore borrowers set-test <id> --disable        # clear (won't un-toggle independent children)
```

Full test mode (`set-test` + filters + `--is-test`): borrowers, identities, documents, deals, assets, borrower-fields, deal-fields, asset-fields, points-of-contact, deal-contacts, authorizations, artifacts, data-models, evaluators, evaluation-rules, policy-rules, rule-trees. Filter-only (no `set-test`): executions, execution-batches.

## Critical traps (read before mutating)

These are silent-failure modes — the API accepts the request and fails later, or "succeeds" while doing nothing. Each is detailed in the linked reference.

1. **v2 workflows: use `apply`, not `create`.** `workflows-v2 apply --body @spec.json` is the one declarative verb for create-or-update. Hand-built `create` bodies produce orphan nodes that save but break the Hub. In a spec, every node `ref` matches `^[a-z0-9][a-z0-9-]*$` (kebab-case, no underscores) and there is exactly one end node. See [workflows-v2](references/workflows-v2.md).
2. **DRAFT executes faithfully — publish sets the alias default and pins entity versions.** A DRAFT v2 workflow runs its full graph (node execution is never gated by status), so executing a DRAFT *by id* is a real pre-publish test. Publishing changes which version the *alias* serves and pins the entity versions (mapping tables, rules, trees, scorecards) it runs, so an entity edit goes live only at the next publish. Test first, `--publish` when you want it live. See [workflows-v2](references/workflows-v2.md).
3. **Execution outputs live on two surfaces.** Per-task outputs come from `/state` (alias-keyed) or `/output` (type-keyed) depending on the engine. Use `altscore executions state <id>` (it auto-falls-back and stamps `._source`). To see which data sources failed and why (provider status/body, node, inputs sent), use `altscore executions failures <id>` instead of crossing notices and task outputs by hand. See [resources](references/resources.md).
4. **`decisionKey` is case-sensitive** and must match a tenant-registered decision (`altscore decisions list`). A mismatch passes lint and fails at runtime. See [credit-decisioning](references/credit-decisioning.md).
5. **Conditional branches use structured `conditions`, not `expression` strings** — the API stores `expression` as a no-op. See [workflows-v2](references/workflows-v2.md).
6. **`workflowAlias` is load-bearing** on credit-decisioning entities (rules, scorecards, mapping-tables, rule-trees) — without it they're invisible to the workflow's pickers. Create them with `--workflow-alias <spec.alias>` after the question path's answers and before the first dry-run; `apply` re-stamps a wrong alias but cannot create a missing one. See [credit-decisioning](references/credit-decisioning.md).
7. **Required fields that live in the body, not as flags**: identities/documents need `borrowerId`/`key` IN THE BODY; v2 field names are camelCase (`nodeId`, `sourceNodeId`). `execute --execution-mode async` returns only `executionId` (poll for status). See [resources](references/resources.md) and [workflows-v2](references/workflows-v2.md).
8. **Infer first, then ask before building, in short rounds: for an update or an edit as much as for a new workflow.** Who is evaluated, the country, the sources, the decision keys and the write targets are readable from the request and the tenant; do not ask them. Ask the business policy nothing states (what happens when a gating source fails, what rejects outright versus goes to review, where cutoffs come from), the brief's own gaps (outcomes it does not cover, units and currency, reference dates and words like "recent", outputs or side effects it never asked for), every open point it lists as pending, and every identifier or rule you cannot trace to the brief or the tenant. Use AskUserQuestion in rounds: frame, details, then confirm the plan with every choice made on the user's behalf; at most 4 questions a round (when more survive, the 4 that change the graph first, the rest in the next round) and 8 in all, recommended option first. Order: questions, answers, entities, then the first dry-run. Mid-build unknowns get another round, never an analogy. When that tool is unavailable, write its payload to `./questions.json` and end the turn before building anything; the spec comes after the answers arrive in `./answers.json`. Build under the recommended options only when the host states nobody will answer. See [workflows-v2](references/workflows-v2.md#discovery-before-authoring-a-guided-question-path-infer-first-then-ask-in-short-rounds).
9. **Author without breaking the engineer next to you.** `--test` on every execute while iterating (live runs write alerts and decisions the client sees and nothing can delete); `lock get` before any write and stop if someone holds it; define a variable before a task version selects it; after the first publish every tenant write needs an explicit go, and a message that reads as feedback or a question is a read-only turn. An alias the brief names that is not in `workflows-v2 list` is a question, not a new workflow (`apply` refuses the near miss with `APPLY_ALIAS_NEAR_MATCH`). See [workflows-v2](references/workflows-v2.md#authoring-loop-how-to-work-a-tenant-without-breaking-the-person-next-to-you).

10. **Default structure: wire directly, decide in entities, compute only indicators.** Every node input is a deep path (`inputs.<x>`, `task_outputs.<ref>.<SOURCE_ID>.data.<field>`, `....isSuccess`, `entity.borrower.<group>.<key>`), never a variable that re-exposes one. `decision_key` comes from a rule-tree; bands are mapping tables; thresholds are evaluation rules or scorecards. Python only computes indicators, one scalar each, at most 6 variables per compute node. `apply` prints `[structure]` advisories with the fix. See [workflows-v2](references/workflows-v2.md#default-structure-wire-directly-decide-in-entities-compute-only-indicators).
11. **Excel files are native: blocks first, then a template, and code last.** A `spreadsheet-builder` is built with blocks (`fields`, `table` with column `type` / `format` / `total` / `formula`, `batch-results`, `artifact`), or with `source: "template"` when the client has its own layout. `source: "code"` and `code` blocks (xlsxwriter Python) are only for what neither can draw (a chart, conditional formatting) or when the user explicitly asks for code; say why when you choose them. Support edits blocks and templates in the Hub and cannot do that with Python. `apply` flags every code-drawn node with a `[structure] spreadsheet-code` advisory. See [workflows-v2](references/workflows-v2.md#build-an-excel-file-and-run-a-flow-when-a-batch-finishes-spreadsheet-builder-batch-results-batchpolicypostprocessing).

## "I want to migrate"

A delivery engineer asking to move a workflow off the legacy v1 engine has not told you the three things you need, because to them they are obvious. Do NOT start reading code and do NOT guess them.

1. Pre-flight silently: `altscore config` (logged in? which tenant?) and `altscore profiles list`. If there is no session, say that `altscore login` needs a **client_id** and a **client_secret** and that it must be run in a terminal — it reads stdin, so you cannot do it for them.
2. Ask, with **AskUserQuestion**, building the options from those reads: which tenant, where the legacy repo lives, how much is in scope. Then, once you can read the repo, which workflows — as a multi-select of the real entry points you found, not free text.
3. Follow `altscore workflows-v2 schema-guide v1Migration`. That section is the doctrine and it is served live; nothing in this repo restates it.
4. Parity is necessary and not sufficient. Fewest custom variables; complicate the ENTITY, not the Python; `*_indicator` becomes evaluation-rules and mapping-tables and the 2/1/0/-1 codes do not survive the port.

Full intake, including the fallback when AskUserQuestion is unavailable: [v1-migration](references/v1-migration.md).

## Reporting a problem (`altscore feedback`)

When the CLI or the platform gets in your way, report it: `altscore feedback` files a ticket in HQ's triage queue, like the Hub's bug widget does, and the team routes it from there.

- **Report:** a command that crashes, returns something wrong or contradicts its `--help` (`--kind bug`); the skill, a reference or `schema-guide` saying something the API does not do (`--kind docs`); a missing command or capability that blocked the task (`--kind suggestion`); a platform failure your spec and data did not cause (`--area workflow-runtime`, `workflow-builder`, `altdata`, ...; the default `cli` is the CLI itself).
- **Don't report:** your own spec or data mistakes, a tenant's configuration, or a question. Check `--help` and `schema-guide` first; if you still cannot tell whether it is a bug or misuse, ask the user before filing.
- **Write it for a stranger.** The title names the defect. The body says what you ran, what you expected, what happened (the exact error) and the smallest repro. Put identifiers in `--context` (`command=`, `execution_id=`, `workflow_alias=`, `workflow_version=`) and long output in `--attach file`. Leave out customer data (names, ID numbers); tokens and secrets are scrubbed for you, PII is not.
- One report per problem. For 7 days the CLI refuses a report with the same title (ignoring case and spacing), kind, area, tenant and environment, and names the earlier ticket; add new findings to that ticket instead of passing `--force`. Changing the kind or area does not make it a new problem.
- File it yourself, and give the user the `HQ-NNNN` and URL it prints. `--dry-run` shows the request without sending it. A 403 means this profile is not an AltScore staff credential: tell the user, don't retry.

```bash
altscore feedback --kind docs --title "workflows-v2.md says X, apply rejects it" \
  --body @report.md --context command="altscore workflows-v2 apply --body @spec.json --dry-run" \
  --attach apply-output.txt
```

## Reference index

Load the file that matches the task:

| Topic | File | Covers |
|---|---|---|
| Core entities | [references/resources.md](references/resources.md) | borrowers, identities, documents, deals, executions (two-surface outputs), packages |
| Workflows v1 | [references/workflows-v1.md](references/workflows-v1.md) | workflow-tasks, task-tests, v1 workflows, input-schema reference, DAG data-flow rules |
| v1 -> v2 migration | [references/v1-migration.md](references/v1-migration.md) | the intake round (login pre-flight, tenant, legacy repo, workflow list), where the doctrine is served from, and the three porting rules parity does not check |
| Node contracts | [references/node-contracts.md](references/node-contracts.md) | `contact` and End `emailReport`, `notices`, `document-extraction`, `spreadsheet-extraction` cells mode, file inputs (`file-ref`, `files upload`, `--input-file`, `tasks-v2 preview`), reading a child workflow's output: inputs, outputs, run-time traps the schema guide does not narrate |
| Workflows v2 | [references/workflows-v2.md](references/workflows-v2.md) | discovery round, authoring loop (test mode, locks, feedback turns), `apply`, tasks-v2, CRUD, lock dance, lifecycle, schedules, import/export, execute, helpers, variable resolution, atomic deal patterns, building an Excel file (`spreadsheet-builder`: native blocks first, then template mode with `spreadsheet upload-template`, code only as the exception), reading a batch (`batch-results` summary / counts / rows) and batch post-processing flows (`batch-policy`, `post-processing`, `batch post-process`), source transformers (`sources transformers`, `sourcesConfig[].transformers`, `transformed.<sourceId>.<alias>.<field>`), sending files from an `http` node (`documents` + `multipart`) |
| Credit decisioning | [references/credit-decisioning.md](references/credit-decisioning.md) | mapping-tables, scorecards, evaluation-rules, decisions, rule-trees, pitfalls |
| KYC/KYB good habits | [references/kyc-kyb-habits.md](references/kyc-kyb-habits.md) | tenant/country-agnostic structural habits for onboarding & screening flows — read before authoring a KYC/KYB/onboarding workflow |
| AltData | [references/altdata.md](references/altdata.md) | source discovery (`describe` pre-flight), data requests, tenant source credentials (per-version profiles, `credentialName`), custom sources (`external-source-configs`: settings replace on update, test-auth/test-request, set-network, sending files with `request_documents` / multipart) |
| Python SDK | [references/sdk.md](references/sdk.md) | in-task SDK, modules, borrower methods, macros, evaluators, reading enrichment packages |
| Report generation | [references/reports.md](references/reports.md) | PDF report components and task patterns |
| Data-models | [references/data-models.md](references/data-models.md) | schema definitions: identity keys, fields, steps, decisions |
| Workflow output fields | [references/output-fields.md](references/output-fields.md) | the `w_` prefix envelope (`w_standard_exec_output`, `w_attachments`, ...) |
| Alerts | [references/alerts.md](references/alerts.md) | policy alerts on borrowers |
| Analytics | [references/analytics.md](references/analytics.md) | metrics, widgets, dashboards, filter helpers; provisioning + verify loop |
| Tenant data explorer | [references/tenant-data-explorer.md](references/tenant-data-explorer.md) | "Explorar mis datos" (beta): choose exposed managed-db tables, browse rows (search/filter/sort/paging), distinct values, per-user column preferences, CSV/Excel export |
