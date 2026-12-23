package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCheckTestMultipartPathsAndLimits(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "frente.jpg")
	os.WriteFile(f, []byte("jpg"), 0o600)
	items := filepath.Join(dir, "items.json")
	os.WriteFile(items, []byte(`[{"tipo":"a"},{"tipo":"b"}]`), 0o600)

	got, err := checkTestMultipart(
		[]string{"0=" + f, "2[1].0=" + f, "3.1[0].value=" + f},
		[]string{`2=[{"tipo":"a"}]`, "3.1=@" + items},
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.pathOrder, ",") != "0,2[1].0,3.1[0].value" || len(got.lists["3.1"]) != 2 {
		t.Fatalf("parsed %+v", got)
	}

	tooMany := "["
	for i := 0; i <= maxTestListElement; i++ {
		if i > 0 {
			tooMany += ","
		}
		tooMany += "{}"
	}
	tooMany += "]"
	for name, c := range map[string][2][]string{
		"not a path":       {{"cedula=" + f}, nil},
		"bad index":        {{"2[x]=" + f}, nil},
		"missing file":     {{"0=" + filepath.Join(dir, "nope.jpg")}, nil},
		"duplicate path":   {{"0=" + f, "0=" + f}, nil},
		"list not array":   {nil, {`2={"tipo":"a"}`}},
		"list bad json":    {nil, {`2=[{`}},
		"list too long":    {nil, {"2=" + tooMany}},
		"list no value":    {nil, {"2="}},
		"list file absent": {nil, {"2=@" + filepath.Join(dir, "nope.json")}},
	} {
		if _, err := checkTestMultipart(c[0], c[1]); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	many := []string{}
	for i := 0; i <= maxTestPartFiles; i++ {
		many = append(many, "1.0["+strconv.Itoa(i)+"].0="+f)
	}
	if _, err := checkTestMultipart(many, nil); err == nil || !strings.Contains(err.Error(), "at most 50") {
		t.Fatalf("more part files than BC takes must be refused locally, got %v", err)
	}
}

// The header carries the declared documents as before plus the $multipart section, in
// the exact shape borrower-central parses (http_test_documents.parse_test_multipart).
func TestTestDocumentsHeaderAddsTheMultipartSection(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "cedula.jpg")
	b := filepath.Join(dir, "frente.jpg")
	os.WriteFile(a, []byte("jpg"), 0o600)
	os.WriteFile(b, []byte("jpg"), 0o600)
	var calls int32
	srv := fakeUploadServer(t, &calls)
	defer srv.Close()

	flags := testFileFlags{
		files:     []string{"cedula=" + a},
		partFiles: []string{"2[0].0=" + b},
		lists:     []string{`2=[{"tipo":"frente"}]`},
	}
	raw, err := testDocumentsHeader(newTestClient(t, srv.URL), flags, "task-1", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("%d uploads, want 2", calls)
	}
	if _, ok := got["cedula"].([]any); !ok {
		t.Fatalf("declared document missing: %s", raw)
	}
	mp, _ := got["$multipart"].(map[string]any)
	files, _ := mp["files"].(map[string]any)
	file, _ := files["2[0].0"].(map[string]any)
	if file["objectName"] == "" || file["fileName"] == nil {
		t.Fatalf("part file missing: %s", raw)
	}
	lists, _ := mp["lists"].(map[string]any)
	if elems, _ := lists["2"].([]any); len(elems) != 1 {
		t.Fatalf("list elements missing: %s", raw)
	}
	for k := range mp {
		if k != "files" && k != "lists" {
			t.Fatalf("BC accepts only files and lists under $multipart, got %q", k)
		}
	}
}

// Only --test-file keeps the exact payload it sent before (no $multipart key at all), so
// a server without the multipart contract keeps working.
func TestTestFileAloneSendsNoMultipartSection(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "cedula.jpg")
	os.WriteFile(a, []byte("jpg"), 0o600)
	var calls int32
	srv := fakeUploadServer(t, &calls)
	defer srv.Close()
	raw, err := testDocumentsHeader(newTestClient(t, srv.URL), testFileFlags{files: []string{"cedula=" + a}}, "task-1", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "$multipart") || !strings.HasPrefix(raw, `{"cedula":[{"objectName":`) {
		t.Fatalf("unexpected payload %s", raw)
	}
}

// A bad part path is refused before anything is uploaded, also the declared documents.
func TestBadPartPathUploadsNothing(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "cedula.jpg")
	os.WriteFile(a, []byte("jpg"), 0o600)
	var calls int32
	srv := fakeUploadServer(t, &calls)
	defer srv.Close()
	flags := testFileFlags{files: []string{"cedula=" + a}, partFiles: []string{"archivo=" + a}}
	if _, err := testDocumentsHeader(newTestClient(t, srv.URL), flags, "task-1", &bytes.Buffer{}); err == nil {
		t.Fatal("expected an error")
	}
	if calls != 0 {
		t.Fatalf("%d uploads before the error", calls)
	}
	if err := checkSingleNodeTestFiles(testFileFlags{lists: []string{"2=[]"}}, ""); err == nil || !strings.Contains(err.Error(), "--test-task-id") {
		t.Fatalf("a --test-list without --test-task-id must be refused, got %v", err)
	}
}
