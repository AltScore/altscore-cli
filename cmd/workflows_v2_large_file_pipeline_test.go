package cmd

import (
	"strings"
	"testing"
)

// The large-file pipeline: read a big CSV, keep the new rows (keepRows), get the last
// period (values), hand the rows on as a reference, write them as CSV, store the file
// in a package and upload the package's files over SFTP.

func extractionTableOptions() map[string]any {
	return map[string]any{
		"fileUrl": "https://example.com/datos.csv",
		"keepRows": map[string]any{"operator": "OR", "items": []any{
			map[string]any{"field": "anio", "operator": "greater_than", "value": "ultimo_anio", "valueType": "variable"},
			map[string]any{"operator": "AND", "items": []any{
				map[string]any{"field": "anio", "operator": "equals", "value": "ultimo_anio", "valueType": "variable"},
				map[string]any{"field": "mes", "operator": "greater_than", "value": "ultimo_mes", "valueType": "variable"},
			}},
		}},
		"columnNames": map[string]any{"ANIO": "anio", "MES": "mes"},
		"values": []any{
			map[string]any{"key": "ultimo_periodo", "op": "max", "column": []any{"anio", "mes"}},
			map[string]any{"key": "filas", "op": "count"},
			map[string]any{"key": "total", "op": "sum", "column": "monto"},
		},
		"rowsOutput": "reference",
	}
}

func extractionMappings() map[string]any {
	return map[string]any{"ultimo_anio": "custom.ultimo_anio", "ultimo_mes": "custom.ultimo_mes"}
}

func TestSpreadsheetTableOptionsAcceptTheContract(t *testing.T) {
	if got := spreadsheetTableOptionsProblems(extractionTableOptions(), extractionMappings()); len(got) != 0 {
		t.Fatalf("the documented table options must pass, got %v", got)
	}
	if got := spreadsheetTableOptionsProblems(map[string]any{"rowsOutput": "inline"}, nil); len(got) != 0 {
		t.Fatalf("rowsOutput inline must pass, got %v", got)
	}
	// BC models populate by field name too.
	snake := map[string]any{"rows_output": "reference", "column_names": map[string]any{"A": "a"}}
	if got := spreadsheetTableOptionsProblems(snake, nil); len(got) != 0 {
		t.Fatalf("snake_case spellings must pass, got %v", got)
	}
	if got := spreadsheetTableOptionsProblems(map[string]any{"fileUrl": "x"}, nil); got != nil {
		t.Fatalf("a config without table options has nothing to check, got %v", got)
	}
}

func TestSpreadsheetTableOptionsProblems(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(cfg map[string]any)
		want   string
	}{
		{"rowsOutput", func(c map[string]any) { c["rowsOutput"] = "file" }, "rowsOutput file"},
		{"columnNames shape", func(c map[string]any) { c["columnNames"] = []any{"a"} }, "columnNames is an object"},
		{"columnNames empty", func(c map[string]any) { c["columnNames"] = map[string]any{"A": ""} }, `columnNames["A"]`},
		{"values op", func(c map[string]any) {
			c["values"] = []any{map[string]any{"key": "k", "op": "median", "column": "x"}}
		}, "op median"},
		{"values key", func(c map[string]any) {
			c["values"] = []any{map[string]any{"op": "max", "column": "x"}}
		}, "has no key"},
		{"values duplicate", func(c map[string]any) {
			c["values"] = []any{map[string]any{"key": "k", "op": "max", "column": "x"}, map[string]any{"key": "k", "op": "min", "column": "x"}}
		}, `"k" appears twice`},
		{"values column", func(c map[string]any) {
			c["values"] = []any{map[string]any{"key": "k", "op": "sum"}}
		}, "column names the column"},
		{"values column list", func(c map[string]any) {
			c["values"] = []any{map[string]any{"key": "k", "op": "max", "column": []any{"anio", ""}}}
		}, "non-empty list"},
		{"keepRows operator", func(c map[string]any) {
			c["keepRows"] = map[string]any{"operator": "AND", "items": []any{
				map[string]any{"field": "anio", "operator": "bigger", "value": "1"}}}
		}, "not a known condition operator"},
		{"keepRows group", func(c map[string]any) {
			c["keepRows"] = map[string]any{"operator": "XOR", "items": []any{}}
		}, "'AND' or 'OR'"},
		{"keepRows unmapped variable", func(c map[string]any) {
			c["keepRows"] = map[string]any{"operator": "AND", "items": []any{
				map[string]any{"field": "anio", "operator": "gt", "value": "task_outputs.prev.anio", "valueType": "variable"}}}
		}, "is not one of this node's inputMappings"},
		{"keepRows valueType", func(c map[string]any) {
			c["keepRows"] = map[string]any{"operator": "AND", "items": []any{
				map[string]any{"field": "anio", "operator": "gt", "value": "1", "valueType": "path"}}}
		}, "valueType path"},
		{"cells mode", func(c map[string]any) {
			c["mode"] = "cells"
		}, "only apply in table mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := extractionTableOptions()
			tc.mutate(cfg)
			got := strings.Join(spreadsheetTableOptionsProblems(cfg, extractionMappings()), "; ")
			if !strings.Contains(got, tc.want) {
				t.Fatalf("want a problem containing %q, got %q", tc.want, got)
			}
		})
	}
}

func TestSpreadsheetExtractionPreflightReportsTableOptions(t *testing.T) {
	cfg := extractionTableOptions()
	if err := preflightTasks(spreadsheetSpec(cfg, extractionMappings())); err != nil {
		t.Fatalf("preflight must accept the table options, got: %v", err)
	}
	cfg = extractionTableOptions()
	cfg["values"] = []any{map[string]any{"key": "k", "op": "avg", "column": "x"}}
	err := preflightTasks(spreadsheetSpec(cfg, extractionMappings()))
	if err == nil || !strings.Contains(err.Error(), `node ref="read"`) || !strings.Contains(err.Error(), "op avg") {
		t.Fatalf("preflight must name the node and the bad op, got: %v", err)
	}
}

func csvBuilderConfig(blocks ...any) map[string]any {
	cfg := sbSheets(sbSheet("Datos", blocks...))
	cfg["fileName"] = "datos.csv"
	cfg["format"] = "csv"
	return cfg
}

func TestSpreadsheetBuilderFormat(t *testing.T) {
	filas := map[string]any{"filas": "task_outputs.leer.rows"}
	table := map[string]any{"type": "table", "rowsFrom": "filas", "columns": "auto"}
	if got := spreadsheetBuilderProblems(sbTask(csvBuilderConfig(table), filas)); len(got) != 0 {
		t.Fatalf("a csv with one sheet and one table must pass, got %v", got)
	}
	xlsx := sbSheets(sbSheet("A", table))
	xlsx["format"] = "xlsx"
	if got := spreadsheetBuilderProblems(sbTask(xlsx, filas)); len(got) != 0 {
		t.Fatalf("format xlsx must pass, got %v", got)
	}

	withTotal := map[string]any{"type": "table", "rowsFrom": "filas", "columns": []any{
		map[string]any{"header": "Monto", "field": "monto", "total": "sum"},
		map[string]any{"header": "Doble", "formula": "=A{row}*2"}}}
	twoSheets := sbSheets(sbSheet("A", table), sbSheet("B", table))
	twoSheets["format"] = "csv"
	template := map[string]any{"format": "csv", "source": "template", "template": map[string]any{"objectName": "attachments/t/x.xlsx"}}
	cases := []struct {
		name string
		cfg  map[string]any
		want []string
	}{
		{"unknown format", func() map[string]any { c := sbSheets(sbSheet("A", table)); c["format"] = "xls"; return c }(), []string{"format xls"}},
		{"not blocks", template, []string{"blocks only"}},
		{"two sheets", twoSheets, []string{"one sheet (got 2)"}},
		{"non-table block", csvBuilderConfig(map[string]any{"type": "fields", "rows": []any{map[string]any{"label": "a", "value": 1}}}), []string{"table blocks only, not 'fields'"}},
		{"total and formula", csvBuilderConfig(withTotal), []string{"no total row", "no formulas"}},
		{"two tables", csvBuilderConfig(table, table), []string{"exactly one table block (got 2 blocks)"}},
		{"title", csvBuilderConfig(map[string]any{"type": "table", "rowsFrom": "filas", "title": "Reporte"}), []string{"no title line"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(spreadsheetBuilderProblems(sbTask(tc.cfg, filas)), "; ")
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("want a problem containing %q, got %q", want, got)
				}
			}
		})
	}
}

func TestSpreadsheetExtractionLiteralsAreNotResidualRefs(t *testing.T) {
	cfg := extractionTableOptions()
	// Column and key names that collide with node refs.
	cfg["columnNames"] = map[string]any{"VENTAS": "ventas"}
	cfg["values"] = []any{map[string]any{"key": "ventas", "op": "max", "column": []any{"ventas", "mes"}}}
	cfg["keepRows"] = map[string]any{"operator": "AND", "items": []any{
		map[string]any{"field": "ventas", "operator": "gt", "value": "ventas", "valueType": "variable"}}}
	body := map[string]any{"type": "spreadsheet-extraction", "spreadsheetExtractionConfig": cfg}
	if err := validateNoResidualSpecRefs(body, map[string]string{"ventas": "ventas-server-1"}, "compose"); err != nil {
		t.Fatalf("extraction literals named like a node must not abort apply, got: %v", err)
	}
	// The guard still sees a real field of the same config.
	body["spreadsheetExtractionConfig"].(map[string]any)["fileUrl"] = "ventas"
	if err := validateNoResidualSpecRefs(body, map[string]string{"ventas": "ventas-server-1"}, "compose"); err == nil {
		t.Fatalf("the subtree exclusion must not blind the rest of the config")
	}
}

func largeFilePipelineSpec(sftpAttachments any) *composeSpec {
	return &composeSpec{
		Alias:      "reporte-mensual",
		Label:      "Reporte mensual",
		Category:   "ACTION",
		ExtraNodes: []map[string]any{{"ref": "start", "type": "start", "label": "Start"}},
		Tasks: []map[string]any{
			{"ref": "leer", "type": "spreadsheet-extraction", "label": "Leer CSV",
				"inputMappings":               extractionMappings(),
				"spreadsheetExtractionConfig": extractionTableOptions()},
			{"ref": "csv", "type": "spreadsheet-builder", "label": "Armar CSV",
				"inputMappings": map[string]any{"filas": "task_outputs.leer.rows"},
				"spreadsheetBuilderConfig": csvBuilderConfig(
					map[string]any{"type": "table", "rowsFrom": "filas", "columns": "auto"})},
			{"ref": "guardar", "type": "package-io", "label": "Guardar",
				"inputMappings": map[string]any{"archivo": "task_outputs.csv.fileUrl"},
				"packageConfig": map[string]any{"mode": "write", "alias": "reporte-mensual", "scope": "tenant",
					"attachments": []any{map[string]any{"token": "archivo", "encoding": "url",
						"optional": true, "multiple": false}}}},
			{"ref": "subir", "type": "sftp", "label": "Subir", "operation": "upload",
				"connectionId": "conn-1", "remotePath": "/in", "attachments": sftpAttachments},
			{"ref": "end", "type": "end", "label": "End"},
		},
		Edges: []map[string]any{
			{"from": "start", "to": "leer"}, {"from": "leer", "to": "csv"}, {"from": "csv", "to": "guardar"},
			{"from": "guardar", "to": "subir"}, {"from": "subir", "to": "end"},
		},
	}
}

func flatNode(t *testing.T, flat map[string]any, ref string) map[string]any {
	t.Helper()
	for _, n := range flat["nodes"].([]map[string]any) {
		if n["ref"] == ref {
			return n
		}
	}
	t.Fatalf("node %q missing from the flat spec", ref)
	return nil
}

func TestLargeFilePipelineAssemblesWithEveryNewKey(t *testing.T) {
	for name, attachments := range map[string]any{
		"template": "{{task_outputs.guardar.attachments}}",
		"list": []any{map[string]any{"attachmentId": "{{task_outputs.guardar.attachments.0.attachmentId}}",
			"fileExtension": "csv", "label": "guardar"}},
	} {
		t.Run(name, func(t *testing.T) {
			capture := newComposeCapture()
			wf, err := composeWorkflowBody(nil, largeFilePipelineSpec(attachments), true, false, true, false, false, true, capture)
			if err != nil {
				t.Fatalf("compose: %v", err)
			}
			flat, err := buildFlatSpecForServer(wf, capture, "reporte-mensual")
			if err != nil {
				t.Fatalf("buildFlatSpecForServer: %v", err)
			}
			leer := asMap(flatNode(t, flat, "leer")["spreadsheetExtractionConfig"])
			for _, key := range []string{"keepRows", "columnNames", "values", "rowsOutput"} {
				if leer[key] == nil {
					t.Errorf("spreadsheetExtractionConfig.%s dropped on the way to the server: %v", key, leer)
				}
			}
			if v := asSlice(leer["values"]); len(v) != 3 || asSlice(asMap(v[0])["column"])[1] != "mes" {
				t.Errorf("values altered: %v", leer["values"])
			}
			if item := asMap(asSlice(asMap(leer["keepRows"])["items"])[0]); item["value"] != "ultimo_anio" {
				t.Errorf("a keepRows variable value is an inputMappings key and must not be rewritten: %v", item)
			}
			if f := asMap(flatNode(t, flat, "csv")["spreadsheetBuilderConfig"])["format"]; f != "csv" {
				t.Errorf("format dropped: %v", f)
			}
			att := asMap(asSlice(asMap(flatNode(t, flat, "guardar")["packageConfig"])["attachments"])[0])
			if att["optional"] != true || att["multiple"] != false {
				t.Errorf("package-io attachment flags dropped: %v", att)
			}
			sftp := flatNode(t, flat, "subir")
			if sftp["attachments"] == nil {
				t.Fatalf("sftp attachments dropped: %v", sftp)
			}
			if _, has := sftp["attachmentId"]; has {
				t.Errorf("no attachmentId may be invented: %v", sftp)
			}
			if !strings.Contains(stringifyForTest(sftp["attachments"]), "task_outputs.guardar.attachments") {
				t.Errorf("the sftp attachments ref must keep the canonical task_outputs.<ref> form: %v", sftp["attachments"])
			}
		})
	}
}

// The sftp attachments ref orders the graph: the upload runs after the package it reads.
func TestSftpAttachmentsTemplateIsADependency(t *testing.T) {
	task := map[string]any{"type": "sftp", "attachments": "{{task_outputs.guardar.attachments}}"}
	refs := deepTaskOutputsRefs(task, residualSpecRefExcludedFields)
	if len(refs) != 1 || refs[0] != "guardar" {
		t.Fatalf("want [guardar], got %v", refs)
	}
	if err := rewriteTaskRefs(task, map[string]string{"guardar": "guardar-srv-1"}, "node"); err != nil {
		t.Fatalf("rewriteTaskRefs: %v", err)
	}
	if task["attachments"] != "{{task_outputs.guardar-srv-1.attachments}}" {
		t.Fatalf("the sftp attachments template must be rewritten, got %v", task["attachments"])
	}
}

// set-mapping and the other helpers rewrite a task by sending its whole body back.
func TestTaskBodyForNewVersionKeepsTheNewKeys(t *testing.T) {
	task := map[string]any{"alias": "x", "version": 2, "type": "sftp", "attachments": "{{task_outputs.a.attachments}}",
		"spreadsheetExtractionConfig": extractionTableOptions(),
		"spreadsheetBuilderConfig":    map[string]any{"format": "csv"},
		"packageConfig":               map[string]any{"attachments": []any{map[string]any{"token": "f", "optional": true, "multiple": true}}}}
	body := taskBodyForNewVersion(task)
	for _, key := range []string{"attachments", "spreadsheetExtractionConfig", "spreadsheetBuilderConfig", "packageConfig"} {
		if body[key] == nil {
			t.Errorf("%s dropped from the new version's body", key)
		}
	}
}

func stringifyForTest(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		parts := make([]string, 0, len(t))
		for _, e := range t {
			parts = append(parts, stringifyForTest(e))
		}
		return strings.Join(parts, ",")
	case map[string]any:
		parts := make([]string, 0, len(t))
		for _, k := range sortedMapKeys(t) {
			parts = append(parts, k+"="+stringifyForTest(t[k]))
		}
		return strings.Join(parts, ",")
	}
	return ""
}
