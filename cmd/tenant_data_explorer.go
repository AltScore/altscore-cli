package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// The tenant-data-explorer command group is the CLI side of "Explorar mis
// datos" (beta): a read-only, spreadsheet-like view over the managed-database
// tables a tenant chooses to expose. The name is deliberately distinct from
// the internal "managed db".
//
// Endpoints wrapped (all on the borrower_central module):
//
//	GET    /v1/tenant-data-explorer/tables                    enabled tables
//	GET    /v1/tenant-data-explorer/available-tables          every user table + enabled flag
//	GET    /v1/tenant-data-explorer/settings                  enabled table names
//	PUT    /v1/tenant-data-explorer/settings                  replace enabled table names
//	POST   /v1/tenant-data-explorer/tables/{table}/rows       page of rows for a query
//	POST   /v1/tenant-data-explorer/tables/{table}/distinct   distinct values of a column
//	GET    /v1/tenant-data-explorer/preferences[/{table}]     per-user column preferences
//	PUT    /v1/tenant-data-explorer/preferences/{table}       save preferences
//	DELETE /v1/tenant-data-explorer/preferences/{table}       reset preferences
//	POST   /v1/exports                                        export (sourceCollection tenant_data_explorer)

const (
	tdeModule           = "borrower_central"
	tdeBasePath         = "/v1/tenant-data-explorer"
	tdeExportCollection = "tenant_data_explorer"
	tdeDefaultPageSize  = 100
	tdeMaxPageSize      = 1000
)

func tdeTablePath(table, suffix string) string {
	return tdeBasePath + "/tables/" + url.PathEscape(table) + suffix
}

func makeTenantDataExplorerGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "tenant-data-explorer",
		Short: "Browse the managed-database tables a tenant exposes (beta)",
		Long: `Browse the tables of the tenant's managed database that the tenant chose to
expose ("Explorar mis datos" in the Hub, beta). Read-only.

- settings / available-tables   choose which tables are exposed (tenant_data_explorer.settings.write)
- tables / rows / distinct      browse the exposed tables (tenant_data_explorer.read)
- preferences                   your own column order / visibility / labels / widths per table
- export                        CSV or Excel export through /v1/exports

The tenant needs the "tenant-data-explorer" feature; without it, or without the
permission, every call answers 403. A tenant without a provisioned managed
database answers 400 TENANT_DATABASE_NOT_PROVISIONED.

Query shape shared by rows, distinct and export (camelCase JSON):
  search:  string                         case-insensitive substring over every column
  filters: {<column>: {values?: [...], excludedValues?: [...], condition?: {op, value?},
                       conditions?: [{op, value?}], join?: and|or}}
           values = set filter (null = blank; [] = no rows); excludedValues = all but these
           condition + conditions (max 5 in total) combine by join (default and;
           one join per column); columns, values and conditions combine with AND
           op: contains | notContains | equals | notEquals | startsWith | endsWith
               | gt | gte | lt | lte | blank | notBlank
  sort:    [{column, direction: asc|desc}]`,
	}
	group.AddCommand(makeTdeTablesCmd())
	group.AddCommand(makeTdeAvailableTablesCmd())
	group.AddCommand(makeTdeSettingsGroupCmd())
	group.AddCommand(makeTdeRowsCmd())
	group.AddCommand(makeTdeDistinctCmd())
	group.AddCommand(makeTdePreferencesGroupCmd())
	group.AddCommand(makeTdeExportCmd())
	return group
}

// tdeGet runs a GET and prints the JSON answer.
func tdeGet(path string) error {
	c, err := loadClient()
	if err != nil {
		return err
	}
	data, _, err := c.Do("GET", tdeModule, path, nil)
	if err != nil {
		return err
	}
	return output.RawJSON(data)
}

// tdeSend runs a request with a body and prints the JSON answer.
func tdeSend(method, path string, body any) error {
	c, err := loadClient()
	if err != nil {
		return err
	}
	data, _, err := c.Do(method, tdeModule, path, body)
	if err != nil {
		return err
	}
	return output.RawJSON(data)
}

// ---------------------------------------------------------------- tables

func makeTdeTablesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tables",
		Short: "List the exposed tables with their columns and row counts",
		Long: `List the tables the tenant exposes that still exist, in the saved order.

Requires tenant_data_explorer.read. Wraps GET /v1/tenant-data-explorer/tables.

Response: [{name, rowCount, columns: [{name, type, kind}]}]
  type = declared SQLite type ("TEXT", "INTEGER", "REAL", "" ...)
  kind = "number" (INTEGER/REAL/NUMERIC affinity) or "text"`,
		Example: `  altscore tenant-data-explorer tables
  altscore tenant-data-explorer tables | jq '.[].name'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tdeGet(tdeBasePath + "/tables")
		},
	}
}

func makeTdeAvailableTablesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "available-tables",
		Short: "List every user table of the managed database and whether it is exposed",
		Long: `List every user table of the tenant's managed database, with an enabled flag.
Internal tables (sqlite_*, _litestream_*, libsql_*, modeling_*) are hidden.

Requires tenant_data_explorer.settings.write.
Wraps GET /v1/tenant-data-explorer/available-tables.

Response: [{name, rowCount, columns: [{name, type, kind}], enabled}]`,
		Example: `  altscore tenant-data-explorer available-tables | jq '.[] | {name, enabled}'`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tdeGet(tdeBasePath + "/available-tables")
		},
	}
}

// ---------------------------------------------------------------- settings

func makeTdeSettingsGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "settings",
		Short: "Read or choose which tables the tenant exposes",
	}
	group.AddCommand(&cobra.Command{
		Use:   "get",
		Short: "Show the exposed table names",
		Long: `Show the names of the tables the tenant exposes, in the saved order.

Requires tenant_data_explorer.read or tenant_data_explorer.settings.write.
Wraps GET /v1/tenant-data-explorer/settings. Response: {tables: [string]}`,
		Example: `  altscore tenant-data-explorer settings get`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tdeGet(tdeBasePath + "/settings")
		},
	})

	var bodyFlag string
	set := &cobra.Command{
		Use:   "set <table>...",
		Short: "Replace the exposed tables (full replace, order kept)",
		Long: `Replace the list of exposed tables. The list is a full replace: a table left
out stops being exposed; the order given is the order the tables are shown.
Pass the names as arguments, or the body {"tables": [...]} via --body or stdin.

Requires tenant_data_explorer.settings.write.
Wraps PUT /v1/tenant-data-explorer/settings. Response: {tables: [string]}.
A name that does not exist or is internal answers 400
TENANT_DATA_EXPLORER_TABLE_NOT_AVAILABLE and nothing changes. See
'available-tables' for the names you can use.`,
		Example: `  altscore tenant-data-explorer settings set clientes ventas
  altscore tenant-data-explorer settings set --body '{"tables":["clientes"]}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && bodyFlag != "" {
				return fmt.Errorf("pass the tables as arguments or --body, not both")
			}
			if len(args) > 0 {
				return tdeSend("PUT", tdeBasePath+"/settings", map[string]any{"tables": args})
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			return tdeSend("PUT", tdeBasePath+"/settings", body)
		},
	}
	set.Flags().StringVar(&bodyFlag, "body", "", `JSON body {"tables":[...]} (or pipe via stdin; supports @file)`)
	group.AddCommand(set)
	return group
}

// ---------------------------------------------------------------- query flags

// tdeQueryFlags are the convenience flags that build or override parts of a
// Query body. --body gives the starting object; each flag that is set then
// overrides its own key (--sort replaces sort, --filter replaces the values of
// the columns it names, keeping any condition the body had on them).
type tdeQueryFlags struct {
	body    string
	search  string
	sorts   []string
	filters []string
}

func (q *tdeQueryFlags) register(cmd *cobra.Command, withSort bool) {
	cmd.Flags().StringVar(&q.body, "body", "", "JSON body to start from (or pipe via stdin; supports @file); flags override its keys")
	cmd.Flags().StringVar(&q.search, "search", "", "global search: case-insensitive substring over every column")
	cmd.Flags().StringArrayVar(&q.filters, "filter", nil, "set filter column=value (repeatable; same column repeated = any of the values)")
	if withSort {
		cmd.Flags().StringArrayVar(&q.sorts, "sort", nil, "sort column[:asc|desc] (repeatable, in priority order)")
	}
}

// build returns the body as a JSON object with the flags merged in. A command
// run with no --body and nothing on stdin starts from {}.
func (q *tdeQueryFlags) build(cmd *cobra.Command) (map[string]any, error) {
	body := map[string]any{}
	raw, err := readBody(q.body)
	switch {
	case errors.Is(err, errNoBody):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(raw, &body); err != nil || body == nil {
			return nil, fmt.Errorf("--body must be a JSON object")
		}
	}
	if cmd.Flags().Changed("search") {
		body["search"] = q.search
	}
	if len(q.sorts) > 0 {
		sort := make([]any, 0, len(q.sorts))
		for _, s := range q.sorts {
			// Only a trailing :asc / :desc is a direction, so a column
			// name that itself holds a colon still works.
			col, dir := s, "asc"
			if i := strings.LastIndex(s, ":"); i >= 0 {
				if d := strings.ToLower(s[i+1:]); d == "asc" || d == "desc" {
					col, dir = s[:i], d
				}
			}
			if col == "" {
				return nil, fmt.Errorf("invalid --sort %q: want column or column:asc|desc", s)
			}
			sort = append(sort, map[string]any{"column": col, "direction": dir})
		}
		body["sort"] = sort
	}
	if len(q.filters) > 0 {
		filters, _ := body["filters"].(map[string]any)
		if filters == nil {
			filters = map[string]any{}
		}
		values := map[string][]any{}
		var order []string
		for _, f := range q.filters {
			i := strings.Index(f, "=")
			if i <= 0 {
				return nil, fmt.Errorf("invalid --filter %q: want column=value", f)
			}
			col := f[:i]
			if _, seen := values[col]; !seen {
				order = append(order, col)
			}
			values[col] = append(values[col], f[i+1:])
		}
		for _, col := range order {
			cf, _ := filters[col].(map[string]any)
			if cf == nil {
				cf = map[string]any{}
			}
			cf["values"] = values[col]
			filters[col] = cf
		}
		body["filters"] = filters
	}
	return body, nil
}

// ---------------------------------------------------------------- rows

func makeTdeRowsCmd() *cobra.Command {
	var q tdeQueryFlags
	var start, limit int
	cmd := &cobra.Command{
		Use:   "rows <table>",
		Short: "Read a page of rows of an exposed table (search, filter, sort)",
		Long: `Read a page of rows of an exposed table.

Requires tenant_data_explorer.read.
Wraps POST /v1/tenant-data-explorer/tables/{table}/rows.

Body: {search?, filters?, sort?, startRow=0, endRow=100} (a page holds at most
1000 rows). Build it with flags, pass the full JSON with --body, or both: the
body is the starting point and each flag set overrides its own key.
  --search s          search
  --sort col[:desc]   sort (repeatable; replaces the body's sort)
  --filter col=value  set filter on col (repeatable; replaces that column's
                      values, keeps its condition). Values are sent as strings;
                      for blanks (null), numbers or conditions use --body.
  --start / --limit   startRow = start, endRow = start + limit

Response: {columns: [{name, type, kind}], rows: [{<column>: value}], count}
  count = total rows matching the query (not the page size). BLOB cells are
  the string "[binary]".
Errors: 404 TENANT_DATA_EXPLORER_TABLE_NOT_ENABLED (table not exposed or gone),
400 TENANT_DATA_EXPLORER_UNKNOWN_COLUMN (sort/filter on a missing column).`,
		Example: `  altscore tenant-data-explorer rows clientes
  altscore tenant-data-explorer rows clientes --search quito --sort monto:desc --limit 50
  altscore tenant-data-explorer rows clientes --filter estado=activo --filter estado=mora --start 100
  altscore tenant-data-explorer rows clientes --body '{"filters":{"monto":{"condition":{"op":"gt","value":1000}}}}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := q.build(cmd)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("start") || cmd.Flags().Changed("limit") {
				if start < 0 {
					return fmt.Errorf("--start must be >= 0")
				}
				if limit < 1 || limit > tdeMaxPageSize {
					return fmt.Errorf("--limit must be between 1 and %d", tdeMaxPageSize)
				}
				body["startRow"] = start
				body["endRow"] = start + limit
			}
			return tdeSend("POST", tdeTablePath(args[0], "/rows"), body)
		},
	}
	q.register(cmd, true)
	cmd.Flags().IntVar(&start, "start", 0, "first row (0-based); sets startRow")
	cmd.Flags().IntVar(&limit, "limit", tdeDefaultPageSize, "rows per page (max 1000); sets endRow = start + limit")
	return cmd
}

// ---------------------------------------------------------------- distinct

func makeTdeDistinctCmd() *cobra.Command {
	var q tdeQueryFlags
	var valueSearch string
	var limit int
	cmd := &cobra.Command{
		Use:   "distinct <table> <column>",
		Short: "List the distinct values of a column, with counts (filter dropdown)",
		Long: `List the distinct values of a column with their counts, the way a spreadsheet
filter dropdown does: search and every filter apply EXCEPT the filter on the
column itself. Sorted by value ascending, nulls first.

Requires tenant_data_explorer.read.
Wraps POST /v1/tenant-data-explorer/tables/{table}/distinct.

Body: {search?, filters?, column, valueSearch?, limit=500 (max 1000)}. --body
is the starting point; the column argument and each flag set override it.
  --value-search s   substring on the value itself
  --limit n          max values returned
  --search / --filter as in 'rows'

Response: {values: [{value, count}], truncated}
  truncated = true when there were more values than the limit.`,
		Example: `  altscore tenant-data-explorer distinct clientes estado
  altscore tenant-data-explorer distinct clientes ciudad --value-search qui --limit 20
  altscore tenant-data-explorer distinct clientes ciudad --filter estado=activo`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := q.build(cmd)
			if err != nil {
				return err
			}
			body["column"] = args[1]
			if cmd.Flags().Changed("value-search") {
				body["valueSearch"] = valueSearch
			}
			if cmd.Flags().Changed("limit") {
				if limit < 1 || limit > tdeMaxPageSize {
					return fmt.Errorf("--limit must be between 1 and %d", tdeMaxPageSize)
				}
				body["limit"] = limit
			}
			return tdeSend("POST", tdeTablePath(args[0], "/distinct"), body)
		},
	}
	q.register(cmd, false)
	cmd.Flags().StringVar(&valueSearch, "value-search", "", "substring to match on the values")
	cmd.Flags().IntVar(&limit, "limit", 500, "max distinct values (max 1000)")
	return cmd
}

// ---------------------------------------------------------------- preferences

func makeTdePreferencesGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "preferences",
		Short: "Your own column order, visibility, labels and widths per table",
		Long: `Per-user column preferences, stored per (tenant, user email, table). They need
a user token: a tenant API token (no email) answers 400.

Shape: {columns: [{name, hidden, label?, width?}]}; list order = column order.
Clients merge it with the live schema: unknown names are ignored, new columns
go at the end, visible.

All preference commands require tenant_data_explorer.read.`,
	}
	group.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "Show your preferences for every table",
		Long: `Show your saved preferences for every table.

Wraps GET /v1/tenant-data-explorer/preferences.
Response: {tables: {<table>: {columns: [...], updatedAt}}}`,
		Example: `  altscore tenant-data-explorer preferences list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tdeGet(tdeBasePath + "/preferences")
		},
	})
	group.AddCommand(&cobra.Command{
		Use:   "get <table>",
		Short: "Show your preferences for one table",
		Long: `Show your saved preferences for one table; 404 when none are saved.

Wraps GET /v1/tenant-data-explorer/preferences/{table}.
Response: {columns: [{name, hidden, label, width}], updatedAt}`,
		Example: `  altscore tenant-data-explorer preferences get clientes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return tdeGet(tdeBasePath + "/preferences/" + url.PathEscape(args[0]))
		},
	})

	var bodyFlag string
	set := &cobra.Command{
		Use:   "set <table>",
		Short: "Save your preferences for one table (full replace)",
		Long: `Save your preferences for one table. Full replace. Pass the JSON body via
--body or stdin.

Wraps PUT /v1/tenant-data-explorer/preferences/{table}. Returns the saved
preferences.

Body: {columns: [{name: string, hidden: bool, label?: string|null, width?: int|null}]}`,
		Example: `  altscore tenant-data-explorer preferences set clientes --body '{"columns":[{"name":"nombre","hidden":false,"label":"Cliente","width":220},{"name":"id","hidden":true}]}'`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			return tdeSend("PUT", tdeBasePath+"/preferences/"+url.PathEscape(args[0]), body)
		},
	}
	set.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin; supports @file)")
	group.AddCommand(set)

	group.AddCommand(&cobra.Command{
		Use:   "reset <table>",
		Short: "Delete your preferences for one table",
		Long: `Delete your preferences for one table, back to the table's own columns.

Wraps DELETE /v1/tenant-data-explorer/preferences/{table}. Prints nothing on
stdout (HTTP 204).`,
		Example: `  altscore tenant-data-explorer preferences reset clientes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			_, status, err := c.Do("DELETE", tdeModule, tdeBasePath+"/preferences/"+url.PathEscape(args[0]), nil)
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Reset preferences for %s (HTTP %d).\n", args[0], status)
			return nil
		},
	})
	return group
}

// ---------------------------------------------------------------- export

func makeTdeExportCmd() *cobra.Command {
	var q tdeQueryFlags
	var format string
	var columns []string
	cmd := &cobra.Command{
		Use:   "export <table>",
		Short: "Export an exposed table to CSV or Excel",
		Long: `Start a CSV or Excel export of an exposed table and print the created export.

Requires tenant_data_explorer.read. Wraps POST /v1/exports with
  {sourceCollection: "tenant_data_explorer", exportFormat: csv|excel,
   filters: {table, search?, filters?, sort?, columns?}}
Capped at 100,000 rows.

--body is the starting 'filters' object (the query plus columns), not the
whole export request; the table argument and each flag set override it.
  --format csv|excel        exportFormat (default csv)
  --column name[=Label]     columns to include, in order, with optional header
                            label (repeatable; omit = every column, original names)
  --search / --filter / --sort as in 'rows'

No flags = the whole table (the Hub's "Tabla completa"). The current view
("Vista actual") = its search, filters, sort and visible columns with labels.

The export runs in the background. There is no exports command in this CLI:
follow it with the generic api command, using the id from the response:
  altscore api GET /v1/exports/<id>             status
  altscore api GET /v1/exports/<id>/download    {signedUrl} once ready`,
		Example: `  altscore tenant-data-explorer export clientes
  altscore tenant-data-explorer export clientes --format excel --filter estado=activo --sort monto:desc \
    --column nombre=Cliente --column monto`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "csv" && format != "excel" {
				return fmt.Errorf("--format must be csv or excel")
			}
			filters, err := q.build(cmd)
			if err != nil {
				return err
			}
			filters["table"] = args[0]
			if len(columns) > 0 {
				cols := make([]any, 0, len(columns))
				for _, c := range columns {
					name, label, hasLabel := strings.Cut(c, "=")
					if name == "" {
						return fmt.Errorf("invalid --column %q: want name or name=Label", c)
					}
					col := map[string]any{"name": name}
					if hasLabel && label != "" {
						col["label"] = label
					}
					cols = append(cols, col)
				}
				filters["columns"] = cols
			}
			body := map[string]any{
				"sourceCollection": tdeExportCollection,
				"exportFormat":     format,
				"filters":          filters,
			}
			return tdeSend("POST", "/v1/exports", body)
		},
	}
	q.register(cmd, true)
	cmd.Flags().StringVar(&format, "format", "csv", "export format: csv or excel")
	cmd.Flags().StringArrayVar(&columns, "column", nil, "column to include, as name or name=Label (repeatable, in order)")
	return cmd
}
