package client

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
)

// PutSignedURL streams a local file to a pre-signed storage URL (as handed out by
// borrower-central's generate-upload-signed-url) and returns the number of bytes sent.
// The URL is absolute and carries its own authorization in the query string, so no
// bearer token or tenant header is sent: storage would reject an Authorization header
// next to a signature. contentType must be the one the URL was signed with.
// ContentLength is set explicitly; an *os.File body would otherwise go out chunked,
// which signed PUTs do not accept. Errors never carry the signed query string.
//
// Redirects are refused: following one would send the signed URL to the next host in
// the Referer header and turn the PUT into a GET whose 200 looks like an upload.
// The reported size is what the transport actually read from the body; a response that
// arrives before the whole body was read is an error, not an upload.
func (c *Client) PutSignedURL(signedURL, filePath, contentType string) (int64, error) {
	redacted := redactQuery(signedURL)
	var want int64
	var read atomic.Int64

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
		read.Store(0)
		body := struct {
			io.Reader
			io.Closer
		}{&countingReader{r: io.LimitReader(f, info.Size()), n: &read}, f}
		req, err := http.NewRequest(http.MethodPut, signedURL, body)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("cannot create request to %s", redacted)
		}
		req.ContentLength = info.Size()
		req.Header.Set("Content-Type", contentType)
		want = info.Size()
		return req, nil
	}

	hc := *c.HTTPClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	if c.Verbose {
		fmt.Fprintf(os.Stderr, "PUT %s\n", redacted)
	}

	resp, err := send(&hc, newRequest)
	if err != nil {
		return 0, redactURLError(err, signedURL, redacted)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return 0, fmt.Errorf("storage refused the upload (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if got := read.Load(); got != want {
		return 0, fmt.Errorf("upload to %s incomplete: storage answered after %d of %d bytes", redacted, got, want)
	}
	return want, nil
}

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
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
