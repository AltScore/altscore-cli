package client

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// PutSignedURL streams a local file to a pre-signed storage URL (as handed out by
// borrower-central's generate-upload-signed-url). The URL is absolute and carries its
// own authorization in the query string, so no bearer token or tenant header is sent:
// storage would reject an Authorization header next to a signature. contentType must be
// the one the URL was signed with. ContentLength is set explicitly; an *os.File body
// would otherwise go out chunked, which signed PUTs do not accept.
func (c *Client) PutSignedURL(signedURL, filePath, contentType string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", filePath, err)
	}

	newRequest := func() (*http.Request, error) {
		f, err := os.Open(filePath)
		if err != nil {
			return nil, fmt.Errorf("cannot open file: %w", err)
		}
		req, err := http.NewRequest(http.MethodPut, signedURL, f)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("cannot create request: %w", err)
		}
		req.ContentLength = info.Size()
		req.Header.Set("Content-Type", contentType)
		return req, nil
	}

	if c.Verbose {
		fmt.Fprintf(os.Stderr, "PUT %s (%d bytes)\n", strings.SplitN(signedURL, "?", 2)[0], info.Size())
	}

	resp, err := send(c.HTTPClient, newRequest)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("storage refused the upload (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
