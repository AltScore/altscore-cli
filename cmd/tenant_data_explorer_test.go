package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type tdeCall struct {
	method string
	path   string
	body   map[string]any
}

// newFakeTDEBackend records every request and answers 204 to DELETE, an echo
// of the path otherwise.
func newFakeTDEBackend(t *testing.T) (*httptest.Server, *[]tdeCall) {
	t.Helper()
	var calls []tdeCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := tdeCall{method: r.Method, path: r.URL.EscapedPath()}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &call.body); err != nil {
				t.Errorf("request body is not a JSON object: %s", raw)
			}
		}
		calls = append(calls, call)
		if r.Method == "DELETE" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// emptyStdin makes readBody see a non-terminal, empty stdin, so a command
// without --body never blocks on the test runner's stdin.
func emptyStdin(t *testing.T) {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = orig; f.Close() })
}

// runTDE runs one tenant-data-explorer command line and returns the single
// request it made.
func runTDE(t *testing.T, args ...string) (tdeCall, string) {
	t.Helper()
	srv, calls := newFakeTDEBackend(t)
	routeLoadClientTo(t, srv.URL)
	emptyStdin(t)
	cmd := makeTenantDataExplorerGroupCmd()
	cmd.SetArgs(args)
	cmd.SetErr(&strings.Builder{})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	out := captureStdoutOf(t, cmd.Execute)
	if out.err != nil {
		t.Fatalf("%v: %v", args, out.err)
	}
	if len(*calls) != 1 {
		t.Fatalf("%v: want 1 request, got %d", args, len(*calls))
	}
	return (*calls)[0], out.text
}

func jsonEqual(t *testing.T, got map[string]any, want string) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, w) {
		g, _ := json.Marshal(got)
		t.Errorf("body\n got %s\nwant %s", g, want)
	}
}

func TestTDEReadCommandsHitTheirRoutes(t *testing.T) {
	cases := []struct {
		args []string
		path string
	}{
		{[]string{"tables"}, "/v1/tenant-data-explorer/tables"},
		{[]string{"available-tables"}, "/v1/tenant-data-explorer/available-tables"},
		{[]string{"settings", "get"}, "/v1/tenant-data-explorer/settings"},
		{[]string{"preferences", "list"}, "/v1/tenant-data-explorer/preferences"},
		{[]string{"preferences", "get", "mi tabla"}, "/v1/tenant-data-explorer/preferences/mi%20tabla"},
	}
	for _, tc := range cases {
		call, out := runTDE(t, tc.args...)
		if call.method != "GET" || call.path != tc.path || call.body != nil {
			t.Errorf("%v: got %s %s %v", tc.args, call.method, call.path, call.body)
		}
		if !strings.Contains(out, `"path"`) {
			t.Errorf("%v: response not printed: %q", tc.args, out)
		}
	}
}

func TestTDESettingsSetFromArgsAndBody(t *testing.T) {
	call, _ := runTDE(t, "settings", "set", "clientes", "ventas")
	if call.method != "PUT" || call.path != "/v1/tenant-data-explorer/settings" {
		t.Errorf("got %s %s", call.method, call.path)
	}
	jsonEqual(t, call.body, `{"tables":["clientes","ventas"]}`)

	call, _ = runTDE(t, "settings", "set", "--body", `{"tables":["a"]}`)
	jsonEqual(t, call.body, `{"tables":["a"]}`)
}

func TestTDESettingsSetRefusesArgsAndBody(t *testing.T) {
	srv, calls := newFakeTDEBackend(t)
	routeLoadClientTo(t, srv.URL)
	cmd := makeTenantDataExplorerGroupCmd()
	cmd.SetArgs([]string{"settings", "set", "a", "--body", `{"tables":["b"]}`})
	cmd.SetErr(&strings.Builder{})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil {
		t.Fatal("want an error")
	}
	if len(*calls) != 0 {
		t.Errorf("no request expected, got %v", *calls)
	}
}

func TestTDERowsWithoutFlagsSendsAnEmptyQuery(t *testing.T) {
	call, _ := runTDE(t, "rows", "clientes")
	if call.method != "POST" || call.path != "/v1/tenant-data-explorer/tables/clientes/rows" {
		t.Errorf("got %s %s", call.method, call.path)
	}
	jsonEqual(t, call.body, `{}`)
}

func TestTDERowsFlagsBuildTheQuery(t *testing.T) {
	call, _ := runTDE(t, "rows", "a/b",
		"--search", "quito",
		"--sort", "monto:desc", "--sort", "nombre",
		"--filter", "estado=activo", "--filter", "estado=mora", "--filter", "ciudad=",
		"--start", "200", "--limit", "50")
	if call.path != "/v1/tenant-data-explorer/tables/a%2Fb/rows" {
		t.Errorf("table not path-escaped: %s", call.path)
	}
	jsonEqual(t, call.body, `{
		"search": "quito",
		"sort": [{"column":"monto","direction":"desc"},{"column":"nombre","direction":"asc"}],
		"filters": {"estado":{"values":["activo","mora"]},"ciudad":{"values":[""]}},
		"startRow": 200, "endRow": 250
	}`)
}

func TestTDERowsFlagsMergeIntoBody(t *testing.T) {
	body := `{"search":"old","startRow":5,"endRow":10,
		"filters":{"estado":{"values":["x"],"condition":{"op":"notBlank"}},"monto":{"condition":{"op":"gt","value":1000}}},
		"sort":[{"column":"x","direction":"asc"}]}`
	call, _ := runTDE(t, "rows", "clientes", "--body", body, "--search", "new", "--filter", "estado=activo")
	// search and the estado values are overridden; the estado condition, the
	// monto filter, the sort and the paging from the body are kept.
	jsonEqual(t, call.body, `{"search":"new","startRow":5,"endRow":10,
		"filters":{"estado":{"values":["activo"],"condition":{"op":"notBlank"}},"monto":{"condition":{"op":"gt","value":1000}}},
		"sort":[{"column":"x","direction":"asc"}]}`)
}

func TestTDERowsBodyFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte(`{"search":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	call, _ := runTDE(t, "rows", "clientes", "--body", "@"+path, "--limit", "10")
	jsonEqual(t, call.body, `{"search":"x","startRow":0,"endRow":10}`)
}

func TestTDERowsRejectsBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"rows", "t", "--limit", "1001"},
		{"rows", "t", "--start", "-1"},
		{"rows", "t", "--filter", "novalue"},
		{"rows", "t", "--sort", ":desc"},
		{"rows", "t", "--body", `[1]`},
		{"distinct", "t", "c", "--limit", "0"},
		{"export", "t", "--format", "pdf"},
		{"export", "t", "--column", "=Label"},
	} {
		srv, calls := newFakeTDEBackend(t)
		routeLoadClientTo(t, srv.URL)
		emptyStdin(t)
		cmd := makeTenantDataExplorerGroupCmd()
		cmd.SetArgs(args)
		cmd.SetErr(&strings.Builder{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		if err := cmd.Execute(); err == nil {
			t.Errorf("%v: want an error", args)
		}
		if len(*calls) != 0 {
			t.Errorf("%v: no request expected", args)
		}
	}
}

func TestTDESortKeepsAColonInTheColumnName(t *testing.T) {
	call, _ := runTDE(t, "rows", "t", "--sort", "a:b", "--sort", "c:d:DESC")
	jsonEqual(t, call.body, `{"sort":[{"column":"a:b","direction":"asc"},{"column":"c:d","direction":"desc"}]}`)
}

func TestTDEDistinct(t *testing.T) {
	call, _ := runTDE(t, "distinct", "clientes", "ciudad",
		"--value-search", "qui", "--limit", "20", "--search", "x", "--filter", "estado=activo")
	if call.method != "POST" || call.path != "/v1/tenant-data-explorer/tables/clientes/distinct" {
		t.Errorf("got %s %s", call.method, call.path)
	}
	jsonEqual(t, call.body, `{"column":"ciudad","valueSearch":"qui","limit":20,"search":"x",
		"filters":{"estado":{"values":["activo"]}}}`)

	call, _ = runTDE(t, "distinct", "clientes", "ciudad", "--body", `{"column":"ignored","limit":7}`)
	jsonEqual(t, call.body, `{"column":"ciudad","limit":7}`)
}

func TestTDEPreferencesSetAndReset(t *testing.T) {
	prefs := `{"columns":[{"name":"nombre","hidden":false,"label":"Cliente","width":220}]}`
	call, _ := runTDE(t, "preferences", "set", "clientes", "--body", prefs)
	if call.method != "PUT" || call.path != "/v1/tenant-data-explorer/preferences/clientes" {
		t.Errorf("got %s %s", call.method, call.path)
	}
	jsonEqual(t, call.body, prefs)

	call, out := runTDE(t, "preferences", "reset", "clientes")
	if call.method != "DELETE" || call.path != "/v1/tenant-data-explorer/preferences/clientes" || call.body != nil {
		t.Errorf("got %s %s %v", call.method, call.path, call.body)
	}
	if out != "" {
		t.Errorf("reset must print nothing on stdout, got %q", out)
	}
}

func TestTDEExportWholeTable(t *testing.T) {
	call, _ := runTDE(t, "export", "clientes")
	if call.method != "POST" || call.path != "/v1/exports" {
		t.Errorf("got %s %s", call.method, call.path)
	}
	jsonEqual(t, call.body, `{"sourceCollection":"tenant_data_explorer","exportFormat":"csv","filters":{"table":"clientes"}}`)
}

func TestTDEExportCurrentView(t *testing.T) {
	call, _ := runTDE(t, "export", "clientes", "--format", "excel",
		"--search", "quito", "--filter", "estado=activo", "--sort", "monto:desc",
		"--column", "nombre=Cliente final", "--column", "monto",
		"--body", `{"table":"ignored","filters":{"monto":{"condition":{"op":"gt","value":10}}}}`)
	jsonEqual(t, call.body, `{"sourceCollection":"tenant_data_explorer","exportFormat":"excel","filters":{
		"table":"clientes","search":"quito",
		"filters":{"monto":{"condition":{"op":"gt","value":10}},"estado":{"values":["activo"]}},
		"sort":[{"column":"monto","direction":"desc"}],
		"columns":[{"name":"nombre","label":"Cliente final"},{"name":"monto"}]}}`)
}
