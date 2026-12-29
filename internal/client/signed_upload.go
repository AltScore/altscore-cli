package client

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// PutSignedURL streams a local file to a pre-signed storage URL (as handed out by
// borrower-central's generate-upload-signed-url) and returns the number of bytes sent.
// The URL is absolute and carries its own authorization in the query string, so no
// bearer token or tenant header is sent: storage would reject an Authorization header
// next to a signature. contentType must be the one the URL was signed with.
// ContentLength is set explicitly; an *os.File body would otherwise go out chunked,
// which signed PUTs do not accept. Errors never carry the signed query string.
func (c *Client) PutSignedURL(signedURL, filePath, contentType string) (int64, error) {
	redacted := redactQuery(signedURL)
	var sent int64

	newRequest := func() (*http.Request, error) {
		f, err := os.Open(filePath)
		if err != nil {
			return nil, fmt.Errorf("cannot open file: %w", err)
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("cannot read %s: %w", filePath, err)
		}
		// Send exactly the size read here, so the reported size is what storage got
		// even if the file changes on disk mid-upload.
		body := struct {
			io.Reader
			io.Closer
		}{io.LimitReader(f, info.Size()), f}
		req, err := http.NewRequest(http.MethodPut, signedURL, body)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("cannot create request to %s", redacted)
		}
		req.ContentLength = info.Size()
		req.Header.Set("Content-Type", contentType)
		sent = info.Size()
		return req, nil
	}

	if c.Verbose {
		fmt.Fprintf(os.Stderr, "PUT %s\n", redacted)
	}

	resp, err := send(c.HTTPClient, newRequest)
	if err != nil {
		return 0, redactURLError(err, signedURL, redacted)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("storage refused the upload (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return sent, nil
}

// redactQuery drops the query string, which is where a signed URL keeps its credential.
func redactQuery(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	}
	return strings.SplitN(raw, "?", 2)[0]
}

// redactURLError keeps the cause of a transport failure but replaces the URL that
// net/http embeds in *url.Error, which would otherwise print the signature.
func redactURLError(err error, signedURL, redacted string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("upload to %s failed: %w", redacted, ue.Err)
	}
	return errors.New(strings.ReplaceAll(err.Error(), signedURL, redacted))
}
