package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseTestFileSpecsGroupsRepeatedDocuments(t *testing.T) {
	order, byKey, err := parseTestFileSpecs([]string{"cedula=./a.jpg", "ruc=./r1.pdf", "ruc=./r=2.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "cedula,ruc" {
		t.Fatalf("order %v", order)
	}
	if strings.Join(byKey["ruc"], ",") != "./r1.pdf,./r=2.pdf" {
		t.Fatalf("ruc files %v", byKey["ruc"])
	}
	for _, bad := range [][]string{{"cedula"}, {"=./a.jpg"}, {"cedula="}} {
		if _, _, err := parseTestFileSpecs(bad); err == nil {
			t.Fatalf("expected an error for %v", bad)
		}
	}
	tooMany := []string{}
	for i := 0; i <= maxTestFilesPerDocument; i++ {
		tooMany = append(tooMany, fmt.Sprintf("ruc=./r%d.pdf", i))
	}
	if _, _, err := parseTestFileSpecs(tooMany); err == nil {
		t.Fatal("more files than BC takes for one document must be refused locally")
	}
}

// fakeUploadServer answers the attachments upload with a fresh object per call.
func fakeUploadServer(t *testing.T, calls *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != fileRefUploadPath {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		n := atomic.AddInt32(calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"fileName":"attachments/t/obj%d.pdf","contentType":"application/pdf"}`, n)
	}))
}

func TestUploadTestDocumentsBuildsTheTestDocumentsObject(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "cedula.jpg")
	b := filepath.Join(dir, "ruc.pdf")
	os.WriteFile(a, []byte("jpg"), 0o600)
	os.WriteFile(b, []byte("pdf"), 0o600)
	var calls int32
	srv := fakeUploadServer(t, &calls)
	defer srv.Close()

	var stderr bytes.Buffer
	docs, err := uploadTestDocuments(newTestClient(t, srv.URL),
		[]string{"cedula=" + a, "certificado_ruc=" + b, "certificado_ruc=" + a}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(docs)
	want := `{"cedula":[{"objectName":"attachments/t/obj1.pdf","fileName":"cedula.jpg"}],` +
		`"certificado_ruc":[{"objectName":"attachments/t/obj2.pdf","fileName":"ruc.pdf"},` +
		`{"objectName":"attachments/t/obj3.pdf","fileName":"cedula.jpg"}]}`
	if string(raw) != want {
		t.Fatalf("testDocuments\n got %s\nwant %s", raw, want)
	}
	if !strings.Contains(stderr.String(), "test document certificado_ruc") {
		t.Fatalf("stderr should say what was uploaded: %q", stderr.String())
	}
}

func TestUploadTestDocumentsChecksEveryPathBeforeUploading(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "cedula.jpg")
	os.WriteFile(a, []byte("jpg"), 0o600)
	var calls int32
	srv := fakeUploadServer(t, &calls)
	defer srv.Close()

	_, err := uploadTestDocuments(newTestClient(t, srv.URL),
		[]string{"cedula=" + a, "ruc=" + filepath.Join(dir, "missing.pdf")}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("a missing file must be refused")
	}
	if calls != 0 {
		t.Fatalf("nothing should be uploaded when a later path is wrong; %d uploads", calls)
	}
}

func TestTestDocumentsHeaderNeedsATestTaskID(t *testing.T) {
	var calls int32
	srv := fakeUploadServer(t, &calls)
	defer srv.Close()
	_, err := testDocumentsHeader(newTestClient(t, srv.URL), testFileFlags{files: []string{"cedula=./a.jpg"}}, "", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--test-task-id") {
		t.Fatalf("expected the --test-task-id hint, got %v", err)
	}
	if calls != 0 {
		t.Fatal("nothing should be uploaded without --test-task-id")
	}
	if got, err := testDocumentsHeader(nil, testFileFlags{}, "", &bytes.Buffer{}); got != "" || err != nil {
		t.Fatalf("no --test-file is a no-op, got %q %v", got, err)
	}
}

func TestExecHeadersCarryTestDocumentsOnlyWhenSet(t *testing.T) {
	h := wfv2ExecHeaders{testTaskID: "node-1"}
	if _, ok := h.asMap()["X-Test-Documents"]; ok {
		t.Fatal("no header without test files")
	}
	h.testDocuments = `{"cedula":[]}`
	if h.asMap()["X-Test-Documents"] != `{"cedula":[]}` {
		t.Fatalf("header missing: %v", h.asMap())
	}
}

func TestCheckSingleNodeTestFilesRunsBeforeAnyUpload(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "cedula.jpg")
	os.WriteFile(ok, []byte("jpg"), 0o600)
	if err := checkSingleNodeTestFiles(testFileFlags{}, ""); err != nil {
		t.Fatalf("no --test-file is a no-op, got %v", err)
	}
	if err := checkSingleNodeTestFiles(testFileFlags{files: []string{"cedula=" + ok}}, ""); err == nil {
		t.Fatal("test files without --test-task-id must be refused")
	}
	if err := checkSingleNodeTestFiles(testFileFlags{files: []string{"cedula=" + filepath.Join(dir, "nope.pdf")}}, "task-1"); err == nil {
		t.Fatal("a missing path must be refused before uploading")
	}
	if err := checkSingleNodeTestFiles(testFileFlags{files: []string{"cedula=" + ok}}, "task-1"); err != nil {
		t.Fatalf("a readable file passes, got %v", err)
	}
}

func TestCheckTestFilesRefusesAnUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "ruc.pdf")
	os.WriteFile(locked, []byte("pdf"), 0o000)
	if _, _, err := checkTestFiles([]string{"ruc=" + locked}); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Fatalf("an unreadable file must be refused before any upload, got %v", err)
	}
}
