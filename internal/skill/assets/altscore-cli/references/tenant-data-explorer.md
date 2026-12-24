## Tenant data explorer ("Explorar mis datos", beta)

A read-only, spreadsheet-like view over the tables of the tenant's managed
database that the tenant chooses to expose. Same backend as the Hub screen
"Explorar mis datos".

Command group: `altscore tenant-data-explorer <tables|available-tables|settings|rows|distinct|preferences|export>`.

Needs the `tenant-data-explorer` feature on the tenant (403 otherwise) and a
provisioned managed database (`400 TENANT_DATABASE_NOT_PROVISIONED`).
Permissions: `tenant_data_explorer.read` (browse, preferences, export) and
`tenant_data_explorer.settings.write` (choose the tables).

### Choosing the exposed tables

```bash
altscore tenant-data-explorer available-tables                 # every user table + enabled (settings.write)
altscore tenant-data-explorer settings get                     # {tables:[...]}
altscore tenant-data-explorer settings set clientes ventas     # FULL replace, order = display order
altscore tenant-data-explorer settings set --body '{"tables":["clientes"]}'
```

Internal tables (`sqlite_*`, `_litestream_*`, `libsql_*`, `modeling_*`) are
never listed. A name that does not exist or is internal answers
`400 TENANT_DATA_EXPLORER_TABLE_NOT_AVAILABLE` and nothing is saved. `settings
set` with one table drops every other one: read `settings get` first when
adding a table.

### Browsing

```bash
altscore tenant-data-explorer tables                                   # [{name,rowCount,columns:[{name,type,kind}]}]
altscore tenant-data-explorer rows clientes                            # first 100 rows
altscore tenant-data-explorer rows clientes --search quito --sort monto:desc --start 100 --limit 50
altscore tenant-data-explorer rows clientes --filter estado=activo --filter estado=mora
altscore tenant-data-explorer rows clientes --body @query.json
altscore tenant-data-explorer distinct clientes ciudad --value-search qui --limit 20
```

`rows` answers `{columns, rows, count}`; `count` is the total matching the
query, not the page size. Pages hold at most 1000 rows (`--limit`), and BLOB
cells come back as `"[binary]"`. `kind` is `number` for INTEGER/REAL/NUMERIC
affinity, else `text`: use it to choose `gt/lt` vs `contains` conditions.

Query body (camelCase), shared by `rows`, `distinct` and `export`:

```json
{
  "search": "quito",
  "filters": {
    "estado": {"values": ["activo", null]},
    "monto":  {"condition": {"op": "gte", "value": 1000}}
  },
  "sort": [{"column": "monto", "direction": "desc"}],
  "startRow": 0, "endRow": 100
}
```

- `values` is a set filter (`null` = blank, `[]` = no rows); `excludedValues`
  keeps everything but those. Values and conditions on one column = AND.
- Several conditions on one column: `condition` plus `conditions` (max 5 in
  total), combined by `join` (`and` default, or `or`; one join per column).
  E.g. `{"nombre": {"condition": {"op": "startsWith", "value": "Comercial"},
  "conditions": [{"op": "startsWith", "value": "Bodega"}], "join": "or"}}`.
  Columns always combine with AND.
- `op`: `contains | notContains | equals | notEquals | startsWith | endsWith |
  gt | gte | lt | lte | blank | notBlank`.
- Flags merge into `--body`: each flag set overrides its key (`--sort` replaces
  `sort`; `--filter col=v` replaces that column's `values`, keeps its
  `condition`). `--filter` values are strings; for `null`, numbers or
  conditions use `--body`.
- `distinct` (`{values:[{value,count}], truncated}`) applies `search` and every
  filter EXCEPT the one on the column itself, like a spreadsheet dropdown.
- `404 TENANT_DATA_EXPLORER_TABLE_NOT_ENABLED` = table not exposed or gone;
  `400 TENANT_DATA_EXPLORER_UNKNOWN_COLUMN` = a sort/filter/column name that is
  not in the table (check `tables`).

### Column preferences (per user)

```bash
altscore tenant-data-explorer preferences list
altscore tenant-data-explorer preferences get clientes       # 404 when none saved
altscore tenant-data-explorer preferences set clientes --body '{"columns":[{"name":"nombre","hidden":false,"label":"Cliente","width":220}]}'
altscore tenant-data-explorer preferences reset clientes
```

Stored per tenant + user email + table, so they need a user login: a tenant
API token answers 400. List order = column order. Unknown names are ignored
and new columns show up at the end.

### Export

```bash
altscore tenant-data-explorer export clientes                          # whole table, CSV
altscore tenant-data-explorer export clientes --format excel --filter estado=activo \
  --sort monto:desc --column nombre=Cliente --column monto            # "current view"
altscore api GET /v1/exports/<id>                                      # status
altscore api GET /v1/exports/<id>/download                             # {signedUrl} once ready
```

Posts `/v1/exports` with `sourceCollection: "tenant_data_explorer"`. `--body`
here is the `filters` object (query plus `columns: [{name, label?}]`), not the
whole request. Omitting `--column` exports every column with its original
name. Capped at 100,000 rows. The CLI has no exports command: follow the export
with `altscore api`.
