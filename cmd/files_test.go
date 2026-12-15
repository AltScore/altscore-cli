package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseInputFileSpecs(t *testing.T) {
	got, err := parseInputFileSpecs([]string{"matriz=./a.xlsx", "doc=./we=ird.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != [2]string{"matriz", "./a.xlsx"} || got[1] != [2]string{"doc", "./we=ird.pdf"} {
		t.Fatalf("unexpected parse: %v", got)
	}
	for _, bad := range [][]string{{"matriz"}, {"=./a.xlsx"}, {"matriz="}, {"a=x", "a=y"}} {
		if _, err := parseInputFileSpecs(bad); err == nil {
			t.Fatalf("expected an error for %v", bad)
		}
	}
}

func TestCheckUploadableFile(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "m.xlsx")
	os.WriteFile(ok, []byte("PK"), 0o600)
	if _, err := checkUploadableFile(ok); err != nil {
		t.Fatalf("a small named file must pass: %v", err)
	}
	empty := filepath.Join(dir, "e.xlsx")
	os.WriteFile(empty, nil, 0o600)
	noext := filepath.Join(dir, "matriz")
	os.WriteFile(noext, []byte("x"), 0o600)
	for _, bad := range []string{empty, noext, dir, filepath.Join(dir, "missing.pdf")} {
		if _, err := checkUploadableFile(bad); err == nil {
			t.Fatalf("expected %s to be refused", bad)
		}
	}
}

func TestWithInputFilesUploadsAndSetsTheReference(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "matriz.xlsx")
	os.WriteFile(path, []byte("PK\x03\x04 fake"), 0o600)

	var uploaded []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != fileRefUploadPath || r.Method != "POST" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			t.Errorf("upload must be multipart, got %q", r.Header.Get("Content-Type"))
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Errorf("no file part: %v", err)
			return
		}
		if header.Filename != "matriz.xlsx" {
			t.Errorf("file name %q", header.Filename)
		}
		uploaded, _ = io.ReadAll(file)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"attachmentId":"9f1c","fileName":"attachments/t/9f1c.xlsx","contentType":"application/vnd.ms-excel"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	out, err := withInputFiles(c, json.RawMessage(`{"cedula":"1"}`), []string{"matriz=" + path}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	json.Unmarshal(out, &body)
	if body["matriz"] != "attachments/t/9f1c.xlsx" || body["cedula"] != "1" {
		t.Fatalf("unexpected body %v", body)
	}
	if string(uploaded) != "PK\x03\x04 fake" {
		t.Fatalf("uploaded bytes %q", uploaded)
	}
	if !strings.Contains(stderr.String(), "attachments/t/9f1c.xlsx") {
		t.Fatalf("stderr should name the reference: %q", stderr.String())
	}
}

func TestWithInputFilesRefusesAnInputTheBodyAlreadySets(t *testing.T) {
	_, err := withInputFiles(nil, json.RawMessage(`{"matriz":"x"}`), []string{"matriz=./m.xlsx"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "already sets") {
		t.Fatalf("expected a refusal, got %v", err)
	}
	if _, err := withInputFiles(nil, json.RawMessage(`[1]`), []string{"m=./m.xlsx"}, io.Discard); err == nil {
		t.Fatal("a non-object body must be refused")
	}
}

func TestUploadRefusesAReferenceOutsideAttachments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.xlsx")
	os.WriteFile(path, []byte("PK"), 0o600)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"fileName":"9f1c.xlsx"}`))
	}))
	defer srv.Close()
	if _, err := uploadFileRef(newTestClient(t, srv.URL), path); err == nil {
		t.Fatal("a flat fileName is not a file reference")
	}
}

func TestSpreadsheetCellsProblem(t *testing.T) {
	cases := map[string]string{
		`{}`:               "",
		`{"mode":"table"}`: "",
		`{"mode":"cells","cells":[{"key":"a","cell":"E9"}]}`: "",
		`{"mode":"matrix"}`:                        "is not",
		`{"mode":"cells"}`:                         "at least one",
		`{"mode":"cells","cells":[{"cell":"E9"}]}`: "no key",
		`{"mode":"cells","cells":[{"key":"a","cell":"E9"},{"key":"a","cell":"E1"}]}`: "twice",
		`{"mode":"cells","cells":[{"key":"a"}]}`:                                     "exactly one",
		`{"mode":"cells","cells":[{"key":"a","cell":"E9","range":"A1:B2"}]}`:         "exactly one",
	}
	for raw, want := range cases {
		var cfg map[string]any
		json.Unmarshal([]byte(raw), &cfg)
		got := spreadsheetCellsProblem(cfg)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want containing %q", raw, got, want)
		}
	}
}

func TestWithInputFilesKeepsOtherInputsByteForByte(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.xlsx")
	os.WriteFile(path, []byte("PK"), 0o600)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"fileName":"attachments/t/m.xlsx"}`))
	}))
	defer srv.Close()
	out, err := withInputFiles(newTestClient(t, srv.URL),
		json.RawMessage(`{"account":9007199254740993,"rate":15.60}`), []string{"matriz=" + path}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `9007199254740993`) || !strings.Contains(string(out), `15.60`) {
		t.Fatalf("numbers were rewritten: %s", out)
	}
}

func TestReadBodyOrEmptyNeverWaitsOnStdinWithFiles(t *testing.T) {
	r, w, _ := os.Pipe() // a stdin that never closes, like a CI step's
	defer w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	done := make(chan json.RawMessage, 1)
	go func() {
		body, _ := readBodyOrEmpty("", []string{"matriz=./m.xlsx"})
		done <- body
	}()
	select {
	case body := <-done:
		if string(body) != `{}` {
			t.Fatalf("body %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readBodyOrEmpty waited on stdin")
	}
}

func TestReadBodyOrEmptyReadsStdinWhenAskedWithDash(t *testing.T) {
	r, w, _ := os.Pipe()
	w.Write([]byte(`{"cedula":"1"}`))
	w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	body, err := readBodyOrEmpty("-", []string{"matriz=./m.xlsx"})
	if err != nil || string(body) != `{"cedula":"1"}` {
		t.Fatalf("body %s err %v", body, err)
	}
}
