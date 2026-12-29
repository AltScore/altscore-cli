package client

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPutSignedURLErrorsNeverCarryTheSignature(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pdf")
	os.WriteFile(path, []byte("%PDF"), 0o600)

	SetRetryDisabled(true)
	defer SetRetryDisabled(false)
	c := &Client{HTTPClient: sharedHTTPClient}
	// Nothing listens on port 1: the dial fails and net/http builds a *url.Error.
	_, err := c.PutSignedURL("http://127.0.0.1:1/bucket/a.pdf?X-Goog-Signature=SECRET", path, "application/pdf")
	if err == nil {
		t.Fatal("expected a transport error")
	}
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "X-Goog") {
		t.Fatalf("error leaks the signed query: %v", err)
	}
	if !strings.Contains(err.Error(), "127.0.0.1:1/bucket/a.pdf") {
		t.Fatalf("error should still name the object: %v", err)
	}
}

func TestPutSignedURLReportsTheBytesSent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pdf")
	os.WriteFile(path, []byte("12345"), 0o600)

	var got int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.ContentLength
	}))
	defer srv.Close()

	c := &Client{HTTPClient: sharedHTTPClient}
	sent, err := c.PutSignedURL(srv.URL+"/a.pdf?sig=1", path, "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	if sent != 5 || got != 5 {
		t.Fatalf("sent %d, server got %d", sent, got)
	}
}

func TestPutSignedURLRefusesRedirects(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pdf")
	os.WriteFile(path, []byte("12345"), 0o600)

	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Referer") + r.URL.RawQuery
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer srv.Close()

	c := &Client{HTTPClient: sharedHTTPClient}
	_, err := c.PutSignedURL(srv.URL+"/a.pdf?X-Goog-Signature=SECRET", path, "application/pdf")
	if err == nil {
		t.Fatal("a redirect must not count as an upload")
	}
	if leaked != "" {
		t.Fatalf("redirect was followed, other host saw %q", leaked)
	}
	if sharedHTTPClient.CheckRedirect != nil {
		t.Fatal("the shared client's redirect policy must stay untouched")
	}
}

func TestPutSignedURLFailsWhenStorageAnswersBeforeTheBody(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.bin")
	os.WriteFile(path, make([]byte, 8<<20), 0o600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	SetRetryDisabled(true)
	defer SetRetryDisabled(false)
	c := &Client{HTTPClient: sharedHTTPClient}
	if sent, err := c.PutSignedURL(srv.URL+"/a.bin?sig=1", path, "application/octet-stream"); err == nil {
		t.Fatalf("early 200 reported as an upload of %d bytes", sent)
	}
}
