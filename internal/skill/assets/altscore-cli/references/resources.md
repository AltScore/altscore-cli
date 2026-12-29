### Borrowers

```bash
# List (with filters and pagination)
altscore borrowers list --per-page 10
altscore borrowers list --filter persona=individual --filter risk-rating=A

# Get by ID
altscore borrowers get <id>

# Create (persona is required: "individual" or "company")
altscore borrowers create --body '{"persona": "individual", "label": "Jane Doe"}'

# Update
altscore borrowers update <id> --body '{"label": "New Name", "tags": ["vip"]}'

# Origin (optional): the channel the borrower came from
altscore borrowers create --body '{"persona": "individual"}' --origin platform
altscore borrowers update <id> --origin conversational-whatsapp   # no --body needed

# Delete
altscore borrowers delete <id>
```

`origin` is one of `conversational-whatsapp`, `conversational-web`, `conversational-email`, `conversational-sms`, `platform`, `batch`. `--origin` is checked before the request and merged into the body; setting `origin` in the body to a different value than `--origin` is an error. A body-only `origin` goes to the backend as-is, which answers 400 `BORROWER_ORIGIN_INVALID` on any other value.

### Identities

Identities are key-value pairs on borrowers (email, tax-id, phone, etc.).

```bash
# List for a borrower
altscore identities list --filter borrower-id=<borrower-id>

# Create (borrowerId and key are required IN THE BODY)
altscore identities create --body '{"borrowerId": "<id>", "key": "email", "value": "j@example.com"}'

# Delete
altscore identities delete <id>
```

### Documents

Documents store structured data on borrowers or deals.

```bash
# List for a borrower
altscore documents list --filter borrower-id=<borrower-id>

# Create (key is required; at least one of borrowerId/dealId required IN THE BODY)
altscore documents create --body '{"borrowerId": "<id>", "key": "financial-statement", "value": {"revenue": 50000}}'

# Upload file attachment to existing document
altscore documents upload <doc-id> --file ./report.pdf

# Delete
altscore documents delete <id>
```

### Deals

```bash
# List
altscore deals list --filter borrower-id=<borrower-id> --filter status=active

# Get by ID
altscore deals get <id>

# Create (label is required)
altscore deals create --body '{"label": "Credit Line Q1", "description": "Working capital"}'

# Update
altscore deals update <id> --body '{"status": "approved", "riskRating": "B+"}'

# Delete (HTTP 204; needs borrowers.write)
altscore deals delete <id>
```

### Users (tenant members and roles)

```bash
# Users with their roles in this tenant and status (active | invited | disabled)
altscore users list

# Roles you can assign (level >= 100 and at or below your own); --all = whole catalogue
altscore users roles

# Invite with roles by name, key or id (repeat --role); Frontegg sends the email
altscore users invite --email ana@example.com --role "Risk Manager" --role data_entry

# Change roles, resend a pending invitation, remove (user = id or email)
altscore users add-roles ana@example.com --role "Data Entry Admin"
altscore users remove-roles ana@example.com --role data_entry
altscore users resend-invite ana@example.com
altscore users remove ana@example.com
```

Writes need a person's credentials (personal API token; a tenant integration key gets 403
`USER_MANAGEMENT_NEEDS_PERSONAL_TOKEN`) with a user-manager role (maintainer, sysadmin,
superadmin, data_entry_admin).
Role levels: a lower number is more privileged. You can only assign or remove roles
with a level STRICTLY greater than your highest role's (Frontegg strict role assignment):
a System Admin (100) cannot give or take System Admin; a Maintainer (20) can. Roles below
level 100 are AltScore-internal and never assignable. Every refusal (403
`ROLE_ABOVE_CALLER_LEVEL`, `ROLE_NOT_ASSIGNABLE`, `USER_MANAGEMENT_FORBIDDEN`) names the
refused role, your highest role and who can do it: relay that to the user verbatim. It all behaves like
the Hub's Settings -> Users; hidden users and the shared workflows@ user are out of reach.
Inviting is outward-facing (it emails a real person): confirm the email and roles with
the user before running it.

### Executions (read-only)

```bash
# List executions
altscore executions list --filter borrower-id=<id> --filter status=complete
altscore executions get <id>

# Query execution outputs (result data across executions)
altscore executions query-outputs --filter borrower-id=<id>
altscore executions query-outputs --filter workflow-alias=my-workflow --per-page 10

# Get a single execution's output (workflow envelope: w_* keys + customOutput)
altscore executions get-output <execution-id>
altscore executions get-output <execution-id> | jq '.output'
altscore executions get-output <execution-id> | jq '.customOutput'

# Get per-task outputs (intent-driven: tries /state first, falls back to /output customOutput).
# The CLI hides the two-surface mess so you don't have to know which collection answered.
altscore executions state <execution-id>

# Drilldowns differ by source. Check ._source to branch:
#   "_source" absent          -> primary /state hit, drill via state.data_flow
#   "_source" == "output_..."  -> fallback used, drill via customOutput keyed by task TYPE
altscore executions state <execution-id> | jq 'if has("_source") then .customOutput else .state.data_flow.task_outputs end'
altscore executions state <execution-id> | jq '.customOutput.scorecard_result[0]'              # fallback shape
altscore executions state <execution-id> | jq '.state.data_flow.task_states | to_entries | map({k:.key, status:.value.status})'  # primary shape

# Which data sources failed in a run (and its sub-flows), and why -- one JSON answer.
# Joins the run's error notices with the altdata node that ran each source and the inputs it
# was sent. Per failure: node, sourceId, sourceVersion, message (no "[id - v]" prefix),
# statusCode, providerResponse (the provider's body; direct/tenant sources only, on a
# backend that records it), sentInputs, trail (sub-flows it came up through, innermost first).
# node / sentInputs / statusCode / providerResponse are null when unknown; exit 0 with failures.
altscore executions failures <execution-id>
altscore executions failures <execution-id> | jq '.failures[] | {sourceId, statusCode, providerResponse}'

# Get attachments from an execution output (returns download URLs)
altscore executions get-output-attachments <execution-id>
altscore executions get-output-attachments <execution-id> | jq '.[].url'
altscore executions get-output-attachments <execution-id> --include-expired   # also files deleted by the workflow's attachments-retention (url null, expiredAt)

# The files of its sub-flows, at any depth (paged; --all walks every page)
altscore executions get-subflow-attachments <execution-id>
altscore executions get-subflow-attachments <execution-id> --all | jq -r '.data[] | "\(.borrowerLabel // .workflowAlias)\t\(.label)\t\(.url)"'
```

> **Per-task vs envelope outputs.** v2 declarative tasks (altdata-enrichment, scorecard, rule-tree, mapping-table, evaluate-rules, conditional, http) do NOT write into the top-level `output` envelope; only the End node does. For a v2 run, `executions get-output | jq '.output'` is the white-box standard output (score, scorecard, rules, decision, ...) when the End node has `endConfig.standardOutput.enabled: true`, and the stub `{"is_success": true}` otherwise. `.customOutput` is `endConfig.outputJson`, or the type-keyed dump below when that is unset.
>
> **Same run, different key names.** `GET /v1/executions/{id}/output` (`executions get-output`) is what integrations read, and it uses the v1 names: `output` and `customOutput`. `workflows-v2 executions <workflowId>` and `workflows-v2 execute --wait` print the internal v2 execution record instead, where the same objects sit under `output.standard_output` and `output.custom_output`. A sync `execute` answers with `executionOutput` and `executionCustomOutput`, as v1 does. To compare a v2 run against v1, read `executions get-output`.
>
> The runtime stores per-task results in two different surfaces depending on the engine variant:
> - `GET /v1/executions/{id}/state` — `state.data_flow.task_outputs.<taskAlias>` (alias-keyed). Hub debug panel reads this. Only present for in-flight or state-persisting executions; often 404 for completed sync v2 runs.
> - `GET /v1/executions/{id}/output` — `customOutput.<task_type>_result[]` (type-keyed, arrays). Always present for completed executions.
>
> `altscore executions state` hides this mess: it tries `/state` first, falls back to `/output` on 404, and stamps `_source: "output_customOutput"` on the fallback response so your `jq` knows which shape to expect. Use `--no-fallback` to opt out.
>
> **Engine-variant drill paths differ — branch on shape, don't assume `data_flow`.** The `state.data_flow.task_outputs` path above is the v2-engine shape. v1-engine executions (e.g. legacy `*-kyc-*` workflows) expose their keys directly under `state` (`state.altdata_requests`, `state.borrower_id`, ...) with no `data_flow` nesting, so the documented path yields `null` for them. Inspect `state | keys` first, then drill.

### Packages (read-only)

```bash
altscore packages list --filter borrower-id=<id> | jq -r '.[] | "\(.id)\t\(.alias)"'   # what the test borrower has
altscore packages get <id>            # envelope: alias, borrowerId, sourceId, tags, contentType
altscore packages content <id>        # the stored payload a package-io node reads: real field names and values
altscore packages attachments <id>    # its files with signed links (what a package-io read with includeAttachments returns)
altscore packages upload <id> <path>  # attach a local file (--label, --metadata); signed URL with no size limit for
                                      # pdf/xlsx/xls/csv/json/zip/docx/txt/images/mp4; other types use the direct upload: 32 MB max, no --metadata
```

Before authoring a rule or a custom variable over a package, run `packages content` on the test borrower's package: the field names in a brief are a description, the content is the contract. A field the brief names and the content lacks is a question for the user, not a fallback in Python.
