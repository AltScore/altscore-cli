package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// registerExternalSourceConfigs wires the "external-source-configs" command
// group: the standard list/get/create/delete actions via registerResource, plus
// a custom update (the backend uses PUT with partial-merge semantics, not the
// generic builder's PATCH), the two operational endpoints test-auth and
// test-request, and the network pair (network-options, set-network).
func registerExternalSourceConfigs() {
	group := registerResource(ResourceDef{
		Name:     "external-source-configs",
		Singular: "external-source-config",
		BasePath: "/v1/external-source-configs",
		Module:   "borrower_central",
		Actions:  []string{"list", "get", "create", "delete"},
		Description: `Manage external source configs (tenant-level wrappers around
AltData sources that add a label, status, and source-specific settings).

These configs back the "External Sources" page in the Hub settings. Each config
references an AltData sourceId and adds a human-readable label,
an active/inactive status, and a free-form settings object the runtime gateway
consumes (auth credentials, endpoint overrides, header maps, etc.).`,
		CreateSchema: `  sourceId: string    [required] AltData source ID this config wraps
  label: string       [required] Human-readable label
  country: string     Country code (optional)
  status: string      "active" | "inactive" (default: "inactive")
  settings: object    Provider-specific config (default: {})

` + externalSourceSettingsHelp,
		ResponseSchema: `  id, sourceId, label, country, status, settings,
  createdAt, updatedAt`,
	})

	group.AddCommand(makeExternalSourceConfigUpdateCmd())
	group.AddCommand(makeExternalSourceConfigTestAuthCmd())
	group.AddCommand(makeExternalSourceConfigTestRequestCmd())
	group.AddCommand(makeExternalSourceConfigNetworkOptionsCmd())
	group.AddCommand(makeExternalSourceConfigSetNetworkCmd())
}

// externalSourceSettingsHelp documents the settings object the configurable
// HTTP gateway reads. The source of truth is the module docstring of
// borrower-central app/gateway/configurable_http.py: change both together.
const externalSourceSettingsHelp = `Settings (* = required for that auth_type). Values marked {{secret:<id>}}
take a placeholder resolved from the tenant secret store (Hub: Settings > Secrets;
here: altscore api POST /v1/stores/secrets).

  auth_type: string   "none" | "api_key" | "basic" | "oauth2_client_credentials"
                      | "custom_token_request"

  api_key:
    api_key_secret_id*           secret whose first value is the key
    api_key_header               header name (default "X-API-Key")

  basic:
    basic_username_secret_id*    secret whose first value is the username
    basic_password_secret_id*    secret whose first value is the password

  oauth2_client_credentials (form-encoded, Basic auth, grant_type=client_credentials):
    token_url*                   token endpoint
    client_id_secret_id*         secret whose first value is the client id
    client_secret_secret_id*     secret whose first value is the client secret
    token_request_params         object merged into the token form; {{secret:<id>}}

  custom_token_request (a hand-written token request, for providers that follow no
  convention; no client id, secret nor grant_type is added):
    token_url*                   token endpoint
    token_request_method         "POST" (default) | "GET" | "PUT" | "PATCH"
    token_request_headers        object of headers; {{secret:<id>}}
    token_request_body_template  JSON object as a string; {{secret:<id>}}. Sent as
                                 query params on GET. Only fixed values and secrets:
                                 the token is cached per source, so any other
                                 {{variable}} is refused
    token_header_name            header the token is sent in (default "Authorization")

  Shared by both token types:
    token_cache_key              secret id the token is cached under (recommended)
    token_response_path          dot path to the token in the response
                                 (default access_token, then token)
    token_expire_mode            "auto" (expires_in) | "manual" | "path"
    token_expire_seconds         lifetime when token_expire_mode is "manual"
    token_expire_path            dot path to the lifetime in seconds when "path"
    token_auth_scheme            prefix before the token (default "Bearer"; "" sends
                                 the raw token)
    A 401 from the provider refreshes the token and retries once.

  Request:
    request_url*                 endpoint; {{variable}} from input keys, {{secret:<id>}}
    request_method               default "POST"
    request_headers              object of headers; {{secret:<id>}}
    request_body                 object body template; {{variable}}, {{secret:<id>}}
    request_body_template        JSON or XML string body; wins over request_body.
                                 In JSON a {{variable}} that is a whole value keeps
                                 the input's type (number, list, object), quoted
                                 or not: "id": {{id}} = "id": "{{id}}"
    request_timeout              seconds
    network                      use set-network instead of editing it here
    input_schema                 list of {field, required, label_en, label_es}

  Files (all optional; absent = the source behaves as before; POST/PUT/PATCH only):
    request_documents            list of {key, documentId | borrowerId+documentKey
                                 | url, filter?, required (default true)}, like the http
                                 node's documents; values take {{variable}} from
                                 the inputs. url must be https on the attachment
                                 allowlist (our signed file URLs). Fetched inside
                                 the call only (20MB per file and per request);
                                 never stored or logged. filter {key, equals}
                                 chooses which file of a stored document to use:
                                 key is label | fileName | extension | mimeType |
                                 metadata.<key>. No match = a missing file;
                                 without filter, the newest
    {{documents.<key>.base64}}   in request_body / request_body_template (JSON or
                                 XML): the newest file of that document; also
                                 .fileName .mimeType .extension .sizeBytes .sha256.
                                 A missing optional document fills null
    request_body_mode            "multipart" sends request_multipart as
                                 multipart/form-data; request_body and
                                 request_body_template are then ignored
    request_multipart            list of parts, each with field and exactly one of
                                 document | text | file | object | list:
                                   {field, document, fileName?, contentType?, allFiles?}
                                     document = a request_documents key, sent as a
                                     file part (newest file; allFiles: true sends
                                     each file under the same field); fileName is
                                     a template
                                   {field, text}
                                     a plain form field; {{variable}},
                                     {{secret:<id>}}, {{documents.<key>.fileName}}
                                   {field, file: {url | documentId | base64
                                    | borrowerId+documentKey, filter?, required?},
                                    fileName?, contentType?}
                                     a file with its own source, not declared in
                                     request_documents
                                   {field, object: {parts, nameFormat?}}
                                     brackets a[k] (default) | dots a.k
                                   {field, list: {items: "{{files}}"
                                    | document: {documentId | borrowerId+documentKey},
                                    each: [parts] | eachValue: {text | file},
                                    nameFormat?, required?}}
                                     one entry per element: brackets a[0][k]
                                     (default) | dots a[0].k, and only with eachValue
                                     emptyBrackets a[] | repeat a. {{item}} and
                                     {{item.<path>}} read the element; over a
                                     document, file: {currentFile: true} is its file
                                 Limits: 100 elements per list, 500 parts, 5 levels.
                                 Ignored unless request_body_mode is "multipart".
    Invalid file settings answer 400 EXTERNAL_SOURCE_INVALID_FILE_SETTINGS on
    create, update and test-request.`

// makeExternalSourceConfigUpdateCmd implements `update <id>` against the
// resource's PUT endpoint. The backend applies exclude_unset to the TOP-LEVEL
// fields only: `settings`, when sent, replaces the stored settings whole. So a
// partial settings object wipes every key it leaves out (URL, auth, ...); to
// change the network alone use set-network, which has its own endpoint.
func makeExternalSourceConfigUpdateCmd() *cobra.Command {
	var bodyFlag string

	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update an external-source-config",
		Long: `Update an external-source-config by ID. Pass a JSON body via --body or
stdin. Omitted top-level fields are left untouched, but settings is NOT merged:
when sent, it REPLACES the stored settings whole, so send the complete object
(read it first with get). To change only the outbound network (AltScore proxy
by country), use set-network instead.

Request body fields (all optional):
  label: string       Human-readable label
  country: string     Country code
  status: string      "active" | "inactive"
  settings: object    Provider-specific config, complete (replaces the stored one)

` + externalSourceSettingsHelp,
		Example: `  altscore external-source-configs update <id> --body '{"status":"active"}'
  altscore external-source-configs get <id> | jq '{settings: (.settings + {request_timeout: 45})}' \
    | altscore external-source-configs update <id>

  # Token from a hand-written request (merges into the stored settings, then test it)
  altscore external-source-configs get <id> | jq '{settings: (.settings + {
      auth_type: "custom_token_request",
      token_url: "https://provider.example/auth/login",
      token_request_body_template: "{\"user\": \"altscore\", \"password\": \"{{secret:provider-password}}\"}",
      token_response_path: "data.token",
      token_cache_key: "provider-token-cache"
    })}' | altscore external-source-configs update <id>
  altscore external-source-configs test-auth <id>

  # Send a borrower document (its id received as input) and two fields as multipart/form-data
  altscore external-source-configs get <id> | jq '{settings: (.settings + {
      request_method: "POST",
      request_documents: [{key: "id_front", documentId: "{{document_id}}", required: true}],
      request_body_mode: "multipart",
      request_multipart: [
        {field: "image", document: "id_front", fileName: "{{person_id}}.jpg"},
        {field: "person_id", text: "{{person_id}}"},
        {field: "api_key", text: "{{secret:provider-key}}"}
      ]
    })}' | altscore external-source-configs update <id>
  altscore external-source-configs test-request <id> \
    --input-keys '{"person_id":"0000000000","document_id":"<document-id>"}'

  # A list of files received as input: files[0][file], files[0][description], files[1][file]...
  altscore external-source-configs get <id> | jq '{settings: (.settings + {
      request_method: "POST",
      request_body_mode: "multipart",
      request_multipart: [
        {field: "files", list: {items: "{{files}}", each: [
          {field: "file", file: {url: "{{item.url}}"}},
          {field: "description", text: "{{item.label}}"}
        ]}}
      ]
    })}' | altscore external-source-configs update <id>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			data, _, err := c.Do("PUT", "borrower_central", "/v1/external-source-configs/"+args[0], body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	return cmd
}

// makeExternalSourceConfigTestAuthCmd hits POST /{id}/test-auth, which exercises
// the configured auth flow against the live provider and returns the gateway's
// diagnostic response.
func makeExternalSourceConfigTestAuthCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test-auth <id>",
		Short: "Test the configured auth for an external-source-config",
		Long: `Run a live auth check against the provider using the config's stored
credentials. Returns the gateway's diagnostic response (success flag, status
code, message, masked details).

A failed check still answers 200: read "success" and "error", not the exit code.
For the token auth types (oauth2_client_credentials, custom_token_request):
  {"success": false, "error": "HTTP 401", "detail": "..."}
                     the provider refused the token request; detail is its body
  "Token URL is not configured"                         settings.token_url is empty
  "Client ID or Client Secret not found in secrets store"
                     OAuth: the secret ids do not exist or are empty
  "The token request body only accepts fixed values ..." a {{variable}} that is not
                     a secret; the message names it
  "The token request body is not valid JSON ..." / "... must be a JSON object"
  "Token request method X is not supported ..."         use GET, POST, PUT or PATCH
When the provider answers, success is token_found (whether token_response_path
matched), token_response is its answer with the token masked, flat_keys lists
the paths it offers, and expires_in_resolved is the lifetime the cache will use.`,
		Example: `  altscore external-source-configs test-auth <id>`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := "/v1/external-source-configs/" + args[0] + "/test-auth"
			data, _, err := c.Do("POST", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

// makeExternalSourceConfigTestRequestCmd hits POST /{id}/test-request with the
// caller-supplied input keys, exercising the full request pipeline.
func makeExternalSourceConfigTestRequestCmd() *cobra.Command {
	var inputKeysFlag string
	var testFiles testFileFlags

	cmd := &cobra.Command{
		Use:   "test-request <id>",
		Short: "Run a sample request through an external-source-config",
		Long: `Execute a sample request against the provider using the config and the
caller-supplied input keys. Returns the gateway's full response envelope.

Pass the input keys as a JSON object via --input-keys or via stdin. The body
sent to the backend is { "inputKeys": <your-object> }.

--test-file <document>=<path> replaces one of the config's declared documents
(settings.request_documents) with a local file for THIS test only: the file is
uploaded privately (the same upload as the Hub's "Archivos de prueba") and sent
as testDocuments. Repeat it; repeat a document to give it several files (a part
with allFiles sends them all). A document without --test-file resolves as
configured. The response then carries "sent": method, content type, size and
every multipart part (name, content type, size; never a value), and "omitted"
with the list elements left out because their file was missing.

A file whose source is written on the part (a file part, or anything inside a
list) has no document key: name it by the part's position with
--test-part-file <part path>=<path>, and give a list its elements for the test
with --test-list <part path>=<json array | @file.json> (what {{item...}} reads;
inside a test element, files come only from --test-part-file). A path follows the
parts as written: 2 is the third part, 2.0 the first child of its object, 2[1].0
the first key of the second element of its list, 2[1].value an element that is
one plain value. At most 50 part files and 10 elements per list.`,
		Example: `  altscore external-source-configs test-request <id> --input-keys '{"taxId":"..."}'
  echo '{"taxId":"..."}' | altscore external-source-configs test-request <id>
  # test with local files instead of the configured documents
  altscore external-source-configs test-request <id> --input-keys '{"ruc":"..."}' \
    --test-file cedula=./cedula.jpg --test-file certificado_ruc=./ruc.pdf
  # a list part (the third one) with two elements, each sending its own file
  altscore external-source-configs test-request <id> --input-keys '{}' \
    --test-list '2=[{"tipo":"frente"},{"tipo":"reverso"}]' \
    --test-part-file '2[0].0=./frente.jpg' --test-part-file '2[1].0=./reverso.jpg'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}

			// Reuse the same JSON-from-flag-or-stdin reader; here the user
			// supplies the inputKeys object directly and we wrap it.
			inputKeys, err := readBody(inputKeysFlag)
			if err != nil {
				return fmt.Errorf("provide inputKeys via --input-keys or stdin: %w", err)
			}

			payload := map[string]any{"inputKeys": inputKeys}
			docs, err := testFiles.build(c, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if docs != nil {
				payload["testDocuments"] = docs
			}
			wrapped, err := json.Marshal(payload)
			if err != nil {
				return err
			}

			path := "/v1/external-source-configs/" + args[0] + "/test-request"
			data, _, err := c.Do("POST", "borrower_central", path, wrapped)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&inputKeysFlag, "input-keys", "", "inputKeys JSON object (or pipe via stdin)")
	bindTestFileFlags(cmd, &testFiles, "<document>=<path>: send a local file as that declared document in this test only (repeatable)")
	return cmd
}

// makeExternalSourceConfigNetworkOptionsCmd lists what settings.network accepts:
// the modes and the countries AltScore's proxy can leave from.
func makeExternalSourceConfigNetworkOptionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "network-options",
		Short: "List the outbound network modes and proxy countries a source can use",
		Long: `List what settings.network accepts: the modes ("direct", "altscore_proxy")
and the countries AltScore's proxy can leave from (ISO codes, plus ANY).`,
		Example: `  altscore external-source-configs network-options`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, _, err := c.Do("GET", "borrower_central", "/v1/external-source-configs/network-options", nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

// networkBody builds the PUT /{id}/network body from set-network's flags.
func networkBody(direct bool, country string) ([]byte, error) {
	country = strings.TrimSpace(country)
	switch {
	case direct && country != "":
		return nil, errors.New("--direct and --country are mutually exclusive")
	case direct:
		return json.Marshal(map[string]string{"mode": "direct"})
	case country != "":
		return json.Marshal(map[string]string{"mode": "altscore_proxy", "country": strings.ToUpper(country)})
	default:
		return nil, errors.New("pass --country <code> to go out through AltScore's proxy, or --direct to stop")
	}
}

func setExternalSourceNetwork(c *client.Client, id string, body []byte) ([]byte, error) {
	data, _, err := c.Do("PUT", "borrower_central", "/v1/external-source-configs/"+id+"/network", body)
	return data, err
}

// makeExternalSourceConfigSetNetworkCmd implements `set-network <id>` against
// PUT /{id}/network, which changes settings.network and keeps every other
// setting as stored (unlike update, which replaces settings whole).
func makeExternalSourceConfigSetNetworkCmd() *cobra.Command {
	var country string
	var direct bool

	cmd := &cobra.Command{
		Use:   "set-network <id>",
		Short: "Route an external-source-config through AltScore's proxy by country, or direct",
		Long: `Set how the source reaches its provider, leaving every other setting as stored.

--country <code>  every request of each call (OAuth token, request, retry)
                  goes out through AltScore's proxy with an IP from that
                  country. Codes: see network-options (e.g. EC, MX, ANY).
                  Each call through the proxy is billed as usage (TOOL-0009),
                  test-request included.
--direct          back to our own egress (the default for a new source).

An unsupported country is refused (400 INVALID_SOURCE_NETWORK) and nothing is saved.`,
		Example: `  altscore external-source-configs set-network <id> --country EC
  altscore external-source-configs set-network <id> --direct`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := networkBody(direct, country)
			if err != nil {
				return err
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, err := setExternalSourceNetwork(c, args[0], body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&country, "country", "", "Exit country of AltScore's proxy (ISO code or ANY)")
	cmd.Flags().BoolVar(&direct, "direct", false, "Stop using the proxy: go out direct")
	return cmd
}
