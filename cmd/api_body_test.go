package cmd

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// withPipeStdin swaps os.Stdin for a pipe that stays open (nothing is written and
// the write end is never closed): the stdin of an agent or script. Any read blocks.
func withPipeStdin(t *testing.T, content string, closeWriter bool) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if content != "" {
		if _, err := w.WriteString(content); err != nil {
			t.Fatal(err)
		}
	}
	if closeWriter {
		w.Close()
	}
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
		w.Close()
	})
}

func TestAPIRequestBodyBodylessMethodsNeverReadStdin(t *testing.T) {
	old := apiStdinGrace
	apiStdinGrace = 200 * time.Millisecond
	t.Cleanup(func() { apiStdinGrace = old })
	for _, method := range []string{"GET", "HEAD", "DELETE", "OPTIONS"} {
		t.Run(method, func(t *testing.T) {
			withPipeStdin(t, "", false)
			done := make(chan struct{})
			var body any
			var err error
			go func() {
				body, err = apiRequestBody(method, "", false)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("%s without --body blocked reading an open stdin", method)
			}
			if err != nil || body != nil {
				t.Fatalf("want nil body and no error, got %v, %v", body, err)
			}
		})
	}
}

func TestAPIRequestBodyPostReadsPipedStdin(t *testing.T) {
	withPipeStdin(t, `{"label":"x"}`, true)
	body, err := apiRequestBody("POST", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if string(body.(json.RawMessage)) != `{"label":"x"}` {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestAPIRequestBodyDeleteWithExplicitStdin(t *testing.T) {
	withPipeStdin(t, `{"ids":["a"]}`, true)
	body, err := apiRequestBody("DELETE", "-", false)
	if err != nil {
		t.Fatal(err)
	}
	if string(body.(json.RawMessage)) != `{"ids":["a"]}` {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestAPIRequestBodyInlineFlagWins(t *testing.T) {
	body, err := apiRequestBody("DELETE", `{"a":1}`, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(body.(json.RawMessage)) != `{"a":1}` {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestAPIRequestBodyPostOnTerminalSendsNoBody(t *testing.T) {
	body, err := apiRequestBody("POST", "", true)
	if err != nil || body != nil {
		t.Fatalf("want nil body and no error, got %v, %v", body, err)
	}
}

func TestDealsHasDeleteCommand(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"deals", "delete"})
	if err != nil || cmd.Name() != "delete" {
		t.Fatalf("altscore deals delete not registered: %v", err)
	}
}

func TestAPIRequestBodyDeleteStillReadsAPipedBody(t *testing.T) {
	// backwards compatibility: `echo '{...}' | altscore api DELETE ...` keeps sending the body
	withPipeStdin(t, `{"roleIds":["r"]}`, true)
	body, err := apiRequestBody("DELETE", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if string(body.(json.RawMessage)) != `{"roleIds":["r"]}` {
		t.Fatalf("unexpected body %v", body)
	}
}

func TestAPIRequestBodyDeleteEmptyOrInvalidStdinSendsNoBody(t *testing.T) {
	for _, in := range []string{"", "not json"} {
		withPipeStdin(t, in, true)
		body, err := apiRequestBody("DELETE", "", false)
		if err != nil || body != nil {
			t.Fatalf("stdin %q: want nil body and no error, got %v, %v", in, body, err)
		}
	}
}
