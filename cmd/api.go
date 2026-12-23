package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

var (
	apiBody   string
	apiModule string
)

var apiCmd = &cobra.Command{
	Use:   "api <METHOD> <path>",
	Short: "Raw API passthrough",
	Long: `Execute a raw HTTP request against the AltScore API.

This is an escape hatch for accessing any API endpoint, including ones
not covered by the built-in resource commands. The path is appended to
the base URL for the selected module.

The module determines which base URL is used:
  borrower_central  (default) Borrower Central API
  cms               CMS API
  altdata           AltData API

METHOD must be an HTTP method: GET, POST, PUT, PATCH, DELETE.

The body can be supplied three ways, mirroring the resource subcommands:
  - inline: --body '{"key":"value"}'
  - from file: --body @path/to/body.json
  - from stdin: --body - , or omit --body and pipe JSON in (only when stdin
    isn't a tty)

GET, HEAD and OPTIONS never read stdin unless you pass --body. DELETE reads
piped stdin only if it starts arriving within a second, so neither hangs in a
script or agent whose stdin stays open.`,
	Example: `  # GET request
  altscore api GET /v1/borrowers?per-page=1

  # POST with inline body
  altscore api POST /v1/borrowers --body '{"label": "Test"}'

  # POST with body from file
  altscore api POST /v2/tasks/end-abc123 --body @end-task.json

  # POST with body from stdin
  echo '{"label":"Test"}' | altscore api POST /v1/borrowers

  # Use a different module
  altscore api GET /v1/content --module cms

  # DELETE (no body, never waits on stdin)
  altscore api DELETE /v1/deals/<id>

  # PATCH request
  altscore api PATCH /v1/borrowers/<id> --body '{"status": "active"}'`,
	Args: cobra.ExactArgs(2),
	RunE: runAPI,
}

func init() {
	apiCmd.Flags().StringVar(&apiBody, "body", "", "JSON request body")
	apiCmd.Flags().StringVar(&apiModule, "module", "borrower_central", "API module (borrower_central, cms, altdata)")
	rootCmd.AddCommand(apiCmd)
}

func runAPI(cmd *cobra.Command, args []string) error {
	method := strings.ToUpper(args[0])
	path := args[1]

	c, err := loadClient()
	if err != nil {
		return err
	}

	body, err := apiRequestBody(method, apiBody, apiStdinIsTerminal())
	if err != nil {
		return err
	}

	data, status, err := c.Do(method, apiModule, path, body)
	if err != nil {
		return err
	}

	if data != nil {
		return output.RawJSON(data)
	}

	fmt.Fprintf(cmd.ErrOrStderr(), "HTTP %d (empty body)\n", status)
	return nil
}

// apiBodylessMethods are the methods that do not read stdin without --body.
// Reading it hung any caller whose stdin is an open, never-written pipe
// (scripts, agents) until it was killed. Their bodies are ignored by the API.
var apiBodylessMethods = map[string]bool{"GET": true, "HEAD": true, "OPTIONS": true}

// apiStdinGrace bounds how long a DELETE without --body waits for piped stdin.
// DELETE can carry a body (`echo '{...}' | altscore api DELETE ...` worked
// before), so it still reads a real pipe, but an open stdin that sends nothing
// no longer blocks it forever.
var apiStdinGrace = time.Second

// apiRequestBody resolves the request body for `altscore api`. --body wins
// (inline JSON, @file, or - for stdin). Without it, a terminal stdin means no
// body; GET/HEAD/OPTIONS never read stdin; DELETE reads piped stdin if it
// starts arriving within apiStdinGrace; any other method reads stdin as before.
func apiRequestBody(method, bodyFlag string, stdinIsTerminal bool) (any, error) {
	switch {
	case bodyFlag == "-":
		return readBodyOrEmpty("-", nil)
	case bodyFlag != "":
		return readBody(bodyFlag)
	case apiBodylessMethods[method] || stdinIsTerminal:
		return nil, nil
	case method == "DELETE":
		data, ok := readWithin(os.Stdin, apiStdinGrace)
		if !ok {
			return nil, nil
		}
		data = []byte(strings.TrimSpace(string(data)))
		var raw json.RawMessage
		if len(data) == 0 || json.Unmarshal(data, &raw) != nil {
			// What DELETE always did with an empty or unreadable stdin: send no body.
			return nil, nil
		}
		return raw, nil
	}
	return readBody("")
}

// readWithin reads r to EOF if its first bytes (or EOF) arrive within d.
// ok=false means nothing came in time; the reader goroutine is then abandoned,
// which is fine for a CLI process that exits after the request.
func readWithin(r io.Reader, d time.Duration) ([]byte, bool) {
	type chunk struct {
		data []byte
		err  error
	}
	first := make(chan chunk, 1)
	go func() {
		buf := make([]byte, 32*1024)
		n, err := r.Read(buf)
		first <- chunk{buf[:n], err}
	}()
	select {
	case c := <-first:
		if c.err != nil {
			return c.data, true
		}
		rest, _ := io.ReadAll(r)
		return append(c.data, rest...), true
	case <-time.After(d):
		return nil, false
	}
}

// apiStdinIsTerminal reports whether stdin is a tty. When piping JSON in,
// it's not -- and we should attempt to read it. When the user is typing,
// it is, and we shouldn't block.
func apiStdinIsTerminal() bool {
	return isStdinTerminal()
}
