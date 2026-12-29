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
)

func TestPackagesUploadUsesSignedURLAndCommits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clientes.xlsx")
	os.WriteFile(path, []byte("PK\x03\x04 fake"), 0o600)

	var put []byte
	var commit map[string]any
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == pkSignedUploadPath:
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if body["fileName"] != "clientes.xlsx" {
				t.Errorf("fileName %q", body["fileName"])
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{
				"signedUrl":    srv.URL + "/storage/abc.xlsx?X-Goog-Signature=x",
				"attachmentId": "abc",
				"fileName":     "abc.xlsx",
				"contentType":  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			})
		case r.Method == "PUT" && r.URL.Path == "/storage/abc.xlsx":
			if r.Header.Get("Authorization") != "" {
				t.Errorf("signed PUT must not carry a bearer token")
			}
			if r.Header.Get("Content-Type") != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
				t.Errorf("content type %q", r.Header.Get("Content-Type"))
			}
			if r.ContentLength <= 0 {
				t.Errorf("signed PUT must send Content-Length, got %d", r.ContentLength)
			}
			put, _ = io.ReadAll(r.Body)
		case r.Method == "POST" && r.URL.Path == pkSignedCommitPath:
			json.NewDecoder(r.Body).Decode(&commit)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"message":"Attachment uploaded successfully"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	res, err := uploadPackageAttachment(c, "pkg-1", path, "clientes", map[string]string{"kind": "input"}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if string(put) != "PK\x03\x04 fake" {
		t.Errorf("stored bytes %q", put)
	}
	if commit["packageId"] != "pkg-1" || commit["attachmentFileName"] != "abc.xlsx" || commit["label"] != "clientes" {
		t.Errorf("commit body %v", commit)
	}
	if md, _ := commit["metadata"].(map[string]any); md["kind"] != "input" {
		t.Errorf("commit metadata %v", commit["metadata"])
	}
	if res.Via != "signed-url" || res.AttachmentID != "abc" || res.FileName != "abc.xlsx" {
		t.Errorf("result %+v", res)
	}
}

func TestPackagesUploadFallsBackToDirectForUnsignedTypes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "datos.tsv")
	os.WriteFile(path, []byte("a\tb"), 0o600)

	var label string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == pkSignedUploadPath:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			w.Write([]byte(`{"code":"BadRequestError","message":"Unsupported file extension: tsv"}`))
		case r.Method == "POST" && r.URL.Path == "/v1/stores/packages/pkg-1/attachments/upload":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				t.Errorf("direct upload must be multipart")
			}
			r.ParseMultipartForm(1 << 20)
			label = r.FormValue("label")
			if _, h, err := r.FormFile("file"); err != nil || h.Filename != "datos.tsv" {
				t.Errorf("file part %v", err)
			}
			w.WriteHeader(201)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	var stderr bytes.Buffer
	res, err := uploadPackageAttachment(c, "pkg-1", path, "datos", nil, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if res.Via != "direct" || label != "datos" {
		t.Errorf("result %+v label %q", res, label)
	}
}

func TestPackagesUploadDoesNotFallBackOnPermissionError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pdf")
	os.WriteFile(path, []byte("%PDF"), 0o600)

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(403)
		w.Write([]byte(`{"code":"Forbidden","message":"missing permission"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	if _, err := uploadPackageAttachment(c, "pkg-1", path, "a", nil, io.Discard); err == nil {
		t.Fatal("expected the 403 to surface")
	}
	if calls != 1 {
		t.Errorf("expected one request, got %d", calls)
	}
}

func TestParsePkMetadataRefusesNullAndNonStrings(t *testing.T) {
	for _, bad := range []string{`null`, `{"kind":null}`, `{"n":1}`, `[1]`, `nope`} {
		if _, err := parsePkMetadata(bad); err == nil {
			t.Errorf("expected %s to be refused", bad)
		}
	}
	md, err := parsePkMetadata(`{"kind":"report"}`)
	if err != nil || md["kind"] != "report" {
		t.Fatalf("valid metadata: %v %v", md, err)
	}
	if md, err := parsePkMetadata("  "); err != nil || md != nil {
		t.Fatalf("empty metadata should be absent: %v %v", md, err)
	}
}

func TestMultipartFileBodySizedSendsExactlyTheCheckedSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "d.tsv")
	os.WriteFile(path, []byte("0123456789"), 0o600)

	newBody, _ := multipartFileBodySized(path, "file", "d.tsv", nil, 4)
	r, _ := newBody()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\r\n0123\r\n") || strings.Contains(string(b), "01234") {
		t.Fatalf("grown file not cut at the checked size: %q", b)
	}

	newBody, _ = multipartFileBodySized(path, "file", "d.tsv", nil, 20)
	r, _ = newBody()
	if _, err := io.ReadAll(r); err == nil || !strings.Contains(err.Error(), "changed while uploading") {
		t.Fatalf("shrunk file must fail, got %v", err)
	}
}
