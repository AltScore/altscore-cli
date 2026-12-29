## Node contracts the schema guide has no notes for

`schema-guide tasks <type>` gives these only introspected fields. What each takes, what it returns and what passes validation but misbehaves at run time:

### `contact` (and End's `emailReport`)

Sends one email. `contactConfig`: `to`, `cc`, `bcc` (comma-separated), `subject`, `body`, `contentType` (`text`|`html`), `senderMode` (`generic` default, or `connector` + `connectorId`), `fromName`, `attachments: [{token, filename}]` (token = an inputMappings key resolving to a URL or a file-ref input, `attachments/<tenant>/...`). Email only: any other `channel` saves and then fails the node. Nothing looks a recipient up for you: map it (`"cust_email": "entity.borrower.points_of_contact.email"`) and write `to: "{cust_email}"`. `{key}` reads this node's inputMappings, a workflow input or a custom variable; `{{inputs.x}}` paths work too; an unresolved placeholder is sent as written.

Output: `task_outputs.<ref>.{isSuccess, channel, messageId, to}`. A bad `to` fails the node; bad `cc`/`bcc` are dropped silently. A test run mails only the user who ran it, subject `[TEST]`.

To mail the outcome use `endConfig.emailReport` (the same fields plus `enabled`, `reportFilename`; its `attachments` tokens take a file-ref too), never a node after End. It sends only when End rendered a PDF, never in a batch run, and a failed send is a notice, not a failure. Its `{key}` reads only End's own inputMappings, and an `entity.*` mapping arrives unresolved there, so map the address into a node upstream.

### `notices`

Adds one `{message, severity}` to the execution's notices (Hub panel, live push) to say why a branch ran. `noticesConfig: {message, severity: info|warning|error}`; `{key}` and `{{task_outputs.<ref>.f}}` placeholders as above. It never stops the run and its output (`isSuccess` always true) is nothing to branch on: stop with an `exception` node, put text in the response with End `outputJson`. Severity is how the notice displays; it never stops the run or marks a data source as failed. A notice on a branch that did not run emits nothing; `debug` is v1-only.

### `document-extraction`

Reads one document and returns the fields you declare. `documentExtractionConfig`: exactly one source of `documentUrl`, `documentBase64` or `rawText` (a config value or an inputMappings entry with that key, the mapping wins; there is no document-id field), `filename`, and `extractionSchema` as an object schema, `{"type": "object", "properties": {"<name>": {"type": "string", "description": "..."}}}`. `apply` refuses a bare map (`{"<name>": "string"}`), which fails at run time; a property whose value is not an object is never asked for. Optional: `instructions`, `provider` (`llm`|`ocr-tools`), `includeFullText`, `retryMissingFields`.

A file the run receives goes in as a **file-ref**, never a signed URL (it expires in 60 minutes and breaks waits, retries and re-runs): declare the workflow input `{"type": "string", "format": "file-ref", "accept": [".pdf", ".png", ".jpg"]}` and map it into `documentUrl` (`"documentUrl": "inputs.estado_cuenta"`). Its value is the `fileName` the attachments upload returns (`attachments/<tenant>/<uuid>.<ext>`): `altscore files upload <path>`, or `--input-file estado_cuenta=<path>` on `execute`. The node reads it from storage and takes the file type from its name. Execute refuses a missing, foreign, disallowed or oversized file with 400 (`FILE_REF_*`) before the run starts.

The same value works in every node field that takes a file, detected by its `attachments/` prefix (no extra setting): `document-extraction` `documentUrl`, `spreadsheet-extraction` `fileUrl`, `spreadsheet-builder` template `fileFrom`, `package-io` write `attachments[].token` (either `encoding`), `contact` and End `emailReport` `attachments[].token`, End `endConfig.attachments[]` (`{"id": "cedula", "type": "url", "url": "{{inputs.cedula}}"}`, so a pdfConfig `attachment` section can insert it), `http` `documents[].url` and multipart `file.url`, and `sftp` upload `attachmentId` (the remote name defaults to the file's own name). A file is read only from the run's own tenant: another tenant's reference is reported as not found (`FILE_REF_NOT_FOUND`).

Output, wired directly with no compute node: `task_outputs.<ref>.fields.<name>` (every declared name, null when absent), `.missingFields` (the null ones; `required` is ignored unless `validateFields` is on, so leave optional fields out), `.isSuccess` (false only when extraction could not run; reason in `.issue`). Gate in a conditional or rule on `isSuccess` `is_true` AND `missingFields` `is_empty`, never `is_empty` alone: it is also true when the node never ran. Per field: `is_not_null`.

Opt-in, all off by default: `validateFields: true` checks the fields against the rules the schema states (`required`, `enum`, `minimum`, `maximum`, `pattern`) and adds `.isValid` and `.issues` (`[{field, code, message}]`); values are never rewritten. `branchOnOutcome: true` routes through `sourceHandle` `valid` | `invalid` | `unreadable` (unreadable = `isSuccess` false) instead of a conditional; with 2+ outgoing edges wire all three or publish refuses (`EXTRACTION_BRANCH_WITHOUT_EDGE`). `inputsOverride: true` lets a field the node maps by its own name (`"inputMappings": {"monto_solicitado": "inputs.monto_solicitado"}`) replace the read value when the run brings one (a person's correction); only the node's own mappings count, and the mapped input should have no default.

### `spreadsheet-extraction` in `cells` mode

The default (`mode` unset or `table`) reads rows under a header row. `mode: "cells"` reads a **form-like template** (a credit evaluation matrix, an application form) where each value has its own cell: `cells: [{key, cell: "E9" | "Sheet!E9", type, required, oneOf, valueMap, minimum, maximum, pattern}]`, a `range: "D16:F16"` with `type: "array"` (non-empty cells in order, `itemType` types them), or a `range: "H33:K41"` with `type: "table"` and `columns: {"concepto": "H", "monto": "J"}` (one object per non-empty row). `valueMap` translates the file's labels to the values the flow expects (`{"RENO AFILIADO IESS": "Renovacion afiliado IESS"}`, case and padding ignored). `anchors: [{cell: "B9", equals: "MONTO SOLICITADO"}]` pins the template: a mismatch reads nothing and the node reports `unreadable`, because a shifted layout gives wrong values.

Output: `task_outputs.<ref>.fields.<key>`, `.isValid`, `.issues` (`MISSING`, `TYPE_MISMATCH`, `NOT_IN_OPTIONS`, `OUT_OF_RANGE`, `PATTERN_MISMATCH`, `FORMULA_NOT_CALCULATED`, `ANCHOR_MISMATCH`, each with its cell), `.provenance.<key>` (`{location, source: file|input}`), `.isSuccess`, `.issue`. A field breaking a rule is an issue, not a failed node. `branchOnOutcome` and `inputsOverride` work as on `document-extraction`. A file input: map a file-ref input into `fileUrl`. Try a config on a real file before running the flow: `altscore tasks-v2 preview <alias> --input-file matriz=<path>` (no execution is created; add `--body '{"config": {...}}'` to try an unsaved config). A formula cell is read by its last calculated value; a file generated by a program may have none (`FORMULA_NOT_CALCULATED`: open and save it in Excel). Legacy `.xls` is not readable.

### `spreadsheet-extraction` in `table` mode: filter, rename, summarize, pass by reference

Table mode needs no compute node to filter or summarize rows. Every option is optional and `apply` checks all of them before any request:
- `keepRows`: a condition group shaped like a conditional's `conditions` (`{operator: AND|OR, items: [{field: <column>, operator, value, valueType} | <nested group>]}`). It keeps the rows that match. With `valueType: "variable"`, `value` is an **inputMappings KEY of this node** (`"ultimo_mes"`), not a path. A `valueType: "value"` value is a literal.
- `columnNames: {"<column in the file>": "<new name>"}`. Rename columns here instead of in Python.
- `values: [{key, op: count|sum|average|min|max|first|last, column: "<col>" | ["<col>", ...]}]`, output at `task_outputs.<ref>.values.<key>`. A list of columns compares the columns in order: `max` over `["anio", "mes"]` is the latest period.
- `rowsOutput: "inline"` (the default: `rows` is a list) | `"reference"`: `rows` becomes `{type: "spreadsheet-rows", path, rowCount, columns}`, plus `rowsPreview` (the first rows). Use `reference` for big files (tens of thousands of rows). Like `batch-results` `rows`, a reference is not a list: map it into a `spreadsheet-builder` table's `rowsFrom` and do not loop over it.

`schema-guide tasks spreadsheet-extraction` is served by the backend and is the live field reference.

### `package-io` write and `sftp` upload: files from one node to the next

A package-io write stores files: `packageConfig.attachments: [{token, encoding: url|base64, label?, fileExtension?, optional?, multiple?}]`, where `token` is an inputMappings key holding the file (a URL or a file-ref input, `"archivo": "inputs.archivo"`). `optional: true` skips a token that resolves to nothing instead of failing the node. `multiple: true` accepts a list of files under one token. The output `task_outputs.<ref>.attachments` is `[{attachmentId, fileExtension, label, ...}]`.

An sftp `upload` takes ONE file with `attachmentId` (an attachment id or a file-ref, e.g. `{{inputs.archivo}}`), or several with the task field `attachments`: a `{{...}}` template or a list that resolves to `[{attachmentId, fileExtension?, label?}]`, usually `"attachments": "{{task_outputs.<package-node>.attachments}}"`. When both are set, `attachmentId` wins, and an upload needs one of the two. Write the long `task_outputs.<ref>` form: `apply` rewrites it and runs the upload after the package node.

### Reading a child workflow's output in the parent

The parent runs the child's ACTIVE version, never your draft, and gets back only the child's End `outputJson` (plus `pdf_url` when the child rendered a PDF). The child's standard output and decision never reach the parent, so emit what the parent needs in the child's `outputJson`.
- Single run (no `inputExpression`, or one resolving to an object): `task_outputs.<childRef>.<outputJsonKey>`. A failed child returns `{}` and the node still succeeds: emit a literal such as `"ok": true` in the child and gate on it.
- Fan-out (`inputExpression` resolving to a list; `runInBatch` is display only): `.items` is `[{index, output} | {index, error}]` in input order, `.summary.{total, success, failed}`; gate on `summary.failed` `eq` 0. Each element is the child's whole input (a scalar arrives as `{item: <v>}`).
- `dispatchMode: "async-batch"` returns a dispatch receipt, no outputs.
- Files: a child's attachments (its PDF report included) stay on the child execution and never reach the parent's output. To show them with the parent, set `endConfig.includeSubflowAttachments: true` on the parent's end node; read them with `altscore executions get-subflow-attachments <parentId>`. A notice a child raises does reach the parent, with `trail` (one `{workflowAlias, executionId, item?}` per level, innermost first) naming the child run it came from.

Pass `borrower_id` (`"borrower_id": "system.primary_borrower_id"`, or a field of every fan-out element): without it the child's sources skip the cache and save no packages. In a fan-out, a child that ends on an `exception` node, times out or hits a graph error lands in `items` as `{index, error}` and counts in `summary.failed`; a single run returns `{}` for any failed child.
