package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// Bubbles an explicit process exit code up to main(); Cobra still prints the wrapped error.
type ExitCodeError struct {
	Code int
	Err  error
}

func (e *ExitCodeError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitCodeError) Unwrap() error { return e.Err }

// Distinguishes a workflow UUID from an alias before calling an alias-only endpoint.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Bridges the alias-only endpoints (versions, lock) and the UUIDs compose returns.
func resolveWorkflowAlias(c *client.Client, aliasOrID string) (string, error) {
	if !uuidPattern.MatchString(aliasOrID) {
		return aliasOrID, nil
	}
	data, _, err := c.Do("GET", "borrower_central", "/v2/workflows/"+aliasOrID, nil)
	if err != nil {
		return "", fmt.Errorf("could not resolve workflow %s: %w", aliasOrID, err)
	}
	var wf map[string]any
	if err := json.Unmarshal(data, &wf); err != nil {
		return "", fmt.Errorf("could not parse workflow %s: %w", aliasOrID, err)
	}
	// `alias` is what the workflow DTO carries; `workflowAlias` covers the nested shapes.
	alias, _ := wf["alias"].(string)
	if alias == "" {
		alias, _ = wf["workflowAlias"].(string)
	}
	if alias == "" {
		return "", fmt.Errorf("workflow %s has no alias field", aliasOrID)
	}
	return alias, nil
}

func makeWfv2PublishCmd() *cobra.Command {
	var lockToken string

	cmd := &cobra.Command{
		Use:   "publish <id>",
		Short: "Publish a v2 workflow draft (DRAFT -> ACTIVE)",
		Long: `Publish a draft workflow. The workflow must be in DRAFT status and pass publish-time validation.

Publish is gated on the edit lock: if ANY lock is held on the workflow's alias
and you don't present its token, the backend answers 423 LOCKED -- including a
lock you acquired yourself. Pass --lock-token whenever you hold one:

    TOKEN=$(altscore workflows-v2 lock acquire my-wf --client-id cli-1 | jq -r .lockToken)
    altscore workflows-v2 publish <draft-id> --lock-token "$TOKEN"

A successful publish releases that lock server-side, so no separate release is
needed afterwards.

Publishing also pins every mapping table, rule tree, scorecard and evaluation
rule the graph references to its current version (config.entityPins; see
'pins'). The new ACTIVE version runs on exactly those versions until it is
published again, so an entity edited after this publish does not reach it.

The response may carry a 'warnings' list; each entry is also printed on stderr
and never changes the exit code. POST_PROCESSING_FLOW_INCOMPATIBLE means this
flow is named as the batch post-processing of other workflows and the version
just published can no longer run that way (see 'post-processing candidates').`,
		Example: `  altscore workflows-v2 publish <id>
  altscore workflows-v2 publish <id> --lock-token $TOKEN`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, err := publishWorkflowV2(c, args[0], lockToken)
			if err != nil {
				return err
			}
			printPublishResponseWarnings(cmd.ErrOrStderr(), data)
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&lockToken, "lock-token", "", "lockToken from 'lock acquire'. Required whenever a lock is held on the workflow, or publish 423s")
	return cmd
}

// BC's publish guard is token-strict: a held lock without its token 423s even for
// the lock's own holder.
func publishWorkflowV2(c *client.Client, workflowID, lockToken string) (json.RawMessage, error) {
	path := fmt.Sprintf("/v2/workflows/%s/publish", workflowID)
	var body any
	if lockToken != "" {
		raw, err := json.Marshal(map[string]string{"lockToken": lockToken})
		if err != nil {
			return nil, fmt.Errorf("encode publish body: %w", err)
		}
		body = json.RawMessage(raw)
	}
	data, _, err := c.Do("POST", "borrower_central", path, body)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func makeWfv2CreateDraftCmd() *cobra.Command {
	var message string
	var forceRecreate bool

	cmd := &cobra.Command{
		Use:   "create-draft <id>",
		Short: "Create or fetch a draft from an ACTIVE v2 workflow",
		Long: `Create a new DRAFT version of an ACTIVE workflow. If a draft already
exists, the existing draft is returned unless --force-recreate is set.
The draft carries no entity pins: it reads the latest mapping tables, rules,
trees and scorecards until it is published.`,
		Example: `  altscore workflows-v2 create-draft <id>
  altscore workflows-v2 create-draft <id> --message "Adding scoring step"
  altscore workflows-v2 create-draft <id> --force-recreate`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body := map[string]any{}
			if message != "" {
				body["message"] = message
			}
			if forceRecreate {
				body["forceRecreate"] = true
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/create-draft", args[0])
			data, _, err := c.Do("POST", "borrower_central", path, json.RawMessage(raw))
			if err != nil {
				return err
			}
			noteCreateDraftResult(cmd.ErrOrStderr(), data)
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&message, "message", "", "draft creation message")
	cmd.Flags().BoolVar(&forceRecreate, "force-recreate", false, "discard existing draft and create a new one")
	return cmd
}

func makeWfv2RevertCmd() *cobra.Command {
	var message string
	var mode string

	cmd := &cobra.Command{
		Use:   "revert <alias-or-id> <version-id>",
		Short: "Revert a v2 workflow draft to a prior version",
		Long: `Write the contents of a prior version (<version-id> is that version's id, from
'versions') into the alias's DRAFT: the open draft is overwritten, or a new one
is created. The ACTIVE version is untouched, so production keeps running as it
is until the draft is published. --mode is sent but the API ignores it: revert
always produces a DRAFT.

What else comes back:
  - every task body, from the reverted version's snapshot, as the task's new
    latest version;
  - every decisioning entity the reverted version pinned (mapping tables, rule
    trees, scorecards, evaluation rules): its pinned content is written back
    as the entity's new latest version (source "revert"), so the draft runs
    what that version ran. Only entities scoped to this workflow's own alias
    (in the pin and live), only their content (never code, workflowAlias or
    isTest), and only while the alias's ACTIVE version itself carries pins.
    An ACTIVE published before 2026-10-14 reads the live entities, so
    restoring them would change production at once: then no entity is
    restored. An entity another workflow owns is never restored.

The draft carries no pins; publishing it pins the restored versions. Check
with '<resource> versions <entity-id>' (the "revert" rows) and, after the
publish, 'workflows-v2 pins <alias>'.`,
		Example: `  altscore workflows-v2 revert my-wf <version-id>
  altscore workflows-v2 revert my-wf <version-id> --mode publish --message "Rollback bad change"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body := map[string]any{}
			if message != "" {
				body["message"] = message
			}
			if mode != "" {
				body["mode"] = mode
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/revert/%s", alias, args[1])
			data, _, err := c.Do("POST", "borrower_central", path, json.RawMessage(raw))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&message, "message", "", "revert message")
	cmd.Flags().StringVar(&mode, "mode", "", `sent as "mode", but the API ignores it: revert always produces a DRAFT; publish it to go live`)
	return cmd
}

func makeWfv2ArchiveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "archive <id>",
		Short:   "Archive all versions of a v2 workflow",
		Long:    `Archive every version sharing the workflow's alias. Returns archivedCount.`,
		Example: `  altscore workflows-v2 archive <id>`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/archive", args[0])
			data, _, err := c.Do("PUT", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2RestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "restore <id>",
		Short:   "Restore an archived v2 workflow",
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 restore <id>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/restore", args[0])
			data, _, err := c.Do("PUT", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2DuplicateCmd() *cobra.Command {
	var newLabel string

	cmd := &cobra.Command{
		Use:   "duplicate <id>",
		Short: "Duplicate a v2 workflow with a new label",
		Long: `Clone a workflow (and its tasks) under a new label. The alias is derived
from the new label; if it collides with an existing alias the API returns 409.`,
		Example: `  altscore workflows-v2 duplicate <id> --new-label "Credit Scoring v2 Copy"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if newLabel == "" {
				return fmt.Errorf("--new-label is required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := json.Marshal(map[string]string{"newLabel": newLabel})
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/duplicate", args[0])
			data, _, err := c.Do("POST", "borrower_central", path, json.RawMessage(body))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&newLabel, "new-label", "", "label for the duplicated workflow (required)")
	return cmd
}

// Each flag is tri-state: "" means unset, so its key stays out of the body.
type wfv2VisibilityFlags struct {
	Hidden              string
	ShowInCustomer      string
	ShowInDeal          string
	BatchPostProcessing string
}

type wfv2VisibilityBody struct {
	Hidden              *bool `json:"hidden,omitempty"`
	ShowInCustomer      *bool `json:"showInCustomer,omitempty"`
	ShowInDeal          *bool `json:"showInDeal,omitempty"`
	BatchPostProcessing *bool `json:"batchPostProcessing,omitempty"`
}

func parseTriStateBool(flag, raw string) (*bool, error) {
	switch raw {
	case "":
		return nil, nil
	case "true", "false":
		v := raw == "true"
		return &v, nil
	}
	return nil, fmt.Errorf("%s must be true or false, got %q", flag, raw)
}

// Passing no flag at all is refused here, before any request.
func buildVisibilityBody(f wfv2VisibilityFlags) (json.RawMessage, error) {
	var body wfv2VisibilityBody
	var err error
	if body.Hidden, err = parseTriStateBool("--hidden", f.Hidden); err != nil {
		return nil, err
	}
	if body.ShowInCustomer, err = parseTriStateBool("--show-in-customer", f.ShowInCustomer); err != nil {
		return nil, err
	}
	if body.ShowInDeal, err = parseTriStateBool("--show-in-deal", f.ShowInDeal); err != nil {
		return nil, err
	}
	if body.BatchPostProcessing, err = parseTriStateBool("--batch-post-processing", f.BatchPostProcessing); err != nil {
		return nil, err
	}
	if body.Hidden == nil && body.ShowInCustomer == nil && body.ShowInDeal == nil && body.BatchPostProcessing == nil {
		return nil, fmt.Errorf("pass at least one of --hidden, --show-in-customer, --show-in-deal, --batch-post-processing")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode visibility body: %w", err)
	}
	return raw, nil
}

func setWorkflowVisibility(c *client.Client, alias string, body json.RawMessage) (json.RawMessage, error) {
	path := fmt.Sprintf("/v2/workflows/%s/visibility", alias)
	data, _, err := c.Do("PATCH", "borrower_central", path, body)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func makeWfv2SetVisibilityCmd() *cobra.Command {
	var flags wfv2VisibilityFlags

	cmd := &cobra.Command{
		Use:   "set-visibility <alias-or-id>",
		Short: "Show or hide a v2 workflow per surface (runner, Customer, Deal)",
		Long: `Set the alias-level visibility flags of a workflow. Each flag is optional and
takes true or false; a flag you do not pass is left untouched. The change
applies to EVERY version of the alias and survives publish and revert.

  --hidden            hide the workflow from the runner page and the seller
                      portal's simulation actions; the Customer and Deal menus
                      follow their own flags (default false)
  --show-in-customer  list the workflow in the Customer profile actions menu
                      (default true: opt-out)
  --show-in-deal      list the workflow in the Deal actions menu
                      (default false: opt-in)
  --batch-post-processing
                      mark the workflow as a batch's post-processing: it reads
                      one finished batch, so it runs by hand or when a batch
                      ends, and execute-batch refuses it (default false; set
                      automatically when a batch policy names it)

At least one flag is required. Returns alias, modifiedCount and the flags sent.`,
		Example: `  altscore workflows-v2 set-visibility my-wf --show-in-deal=true
  altscore workflows-v2 set-visibility my-wf --hidden=true
  altscore workflows-v2 set-visibility my-wf --show-in-customer=false --show-in-deal=true
  altscore workflows-v2 set-visibility post-kyc --batch-post-processing=true`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := buildVisibilityBody(flags)
			if err != nil {
				return err
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			data, err := setWorkflowVisibility(c, alias, body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&flags.Hidden, "hidden", "", "true|false: hide from the runner page (Customer/Deal menus follow their own flags)")
	cmd.Flags().StringVar(&flags.ShowInCustomer, "show-in-customer", "", "true|false: list in the Customer profile actions menu (unset = true)")
	cmd.Flags().StringVar(&flags.ShowInDeal, "show-in-deal", "", "true|false: list in the Deal actions menu (unset = false)")
	cmd.Flags().StringVar(&flags.BatchPostProcessing, "batch-post-processing", "", "true|false: mark as a batch's post-processing, never run as a batch (unset = false)")
	return cmd
}

func makeWfv2LockGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "lock",
		Short: "Manage edit locks on a v2 workflow",
		Long: `v2 workflows require an edit lock before mutations. Acquire a lock,
heartbeat it periodically while editing, and release it when done.`,
	}
	group.AddCommand(makeWfv2LockGetCmd())
	group.AddCommand(makeWfv2LockAcquireCmd())
	group.AddCommand(makeWfv2LockHeartbeatCmd())
	group.AddCommand(makeWfv2LockReleaseCmd())
	group.AddCommand(makeWfv2LockForceReleaseCmd())
	return group
}

func makeWfv2LockGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "get <alias-or-id>",
		Short:   "Inspect lock status for a v2 workflow",
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 lock get my-wf`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/lock", alias)
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2LockAcquireCmd() *cobra.Command {
	var clientID string

	cmd := &cobra.Command{
		Use:   "acquire <alias-or-id>",
		Short: "Acquire an edit lock on a v2 workflow",
		Long: `Returns lockToken, expiresAt, and ttl. Save the lockToken; you will need it for heartbeat, autosave, publish, and release.

Locks are keyed by workflow ALIAS. A UUID argument is resolved to its alias
first -- locking a raw id would create a lock nobody else looks at (the Hub and
the autosave/publish guard both key by alias), leaving you unprotected while
believing otherwise.`,
		Args: cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 lock acquire my-wf
  altscore workflows-v2 lock acquire my-wf --client-id agent-session-7`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			if clientID == "" {
				clientID = defaultLockClientID(c.ProfileName)
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			body, err := json.Marshal(map[string]string{"clientId": clientID})
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/lock", alias)
			data, _, err := c.Do("POST", "borrower_central", path, json.RawMessage(body))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&clientID, "client-id", "", "stable identifier for the lock holder (default: cli-<profile>-<host>-<pid>, unique to this process)")
	return cmd
}

func makeWfv2LockHeartbeatCmd() *cobra.Command {
	var token string

	cmd := &cobra.Command{
		Use:     "heartbeat <alias-or-id>",
		Short:   "Renew lock TTL via lockToken",
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 lock heartbeat my-wf --token $TOKEN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if token == "" {
				return fmt.Errorf("--token is required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			body, err := json.Marshal(map[string]string{"lockToken": token})
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/lock/heartbeat", alias)
			data, _, err := c.Do("PUT", "borrower_central", path, json.RawMessage(body))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&token, "lock-token", "", "lockToken returned from lock acquire (required)")
	cmd.Flags().StringVar(&token, "token", "", "alias for --lock-token")
	cmd.Flags().MarkHidden("token")
	return cmd
}

func makeWfv2LockReleaseCmd() *cobra.Command {
	var token string

	cmd := &cobra.Command{
		Use:   "release <alias-or-id>",
		Short: "Release a v2 workflow edit lock you hold",
		Long: `Release an edit lock using the lockToken returned by 'lock acquire'.
Only the holder can release this way -- the token proves ownership.

If you don't have the token (e.g. an automation died without releasing,
or another session lost track of it), use 'workflows-v2 lock force-release
<alias>' instead. That endpoint requires admin permission but doesn't
need the token.

Note: --client-id (used by acquire and the autosave helpers like add-node)
is NOT a substitute for --lock-token here. The release endpoint
authenticates by token, not client id.`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 lock release my-wf --lock-token $TOKEN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if token == "" {
				return fmt.Errorf("--lock-token is required. " +
					"If you've lost the token, use 'altscore workflows-v2 lock force-release <alias>' instead (admin only).")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			body, err := json.Marshal(map[string]string{"lockToken": token})
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/lock", alias)
			data, _, err := c.Do("DELETE", "borrower_central", path, json.RawMessage(body))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&token, "lock-token", "", "lockToken to release (required)")
	cmd.Flags().StringVar(&token, "token", "", "alias for --lock-token")
	cmd.Flags().MarkHidden("token")
	return cmd
}

func makeWfv2LockForceReleaseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "force-release <alias-or-id>",
		Short: "Force-release a stuck lock (admin)",
		Long: `Use only when the lock holder is gone and a normal release is impossible. Gated on workflows.write -- the same permission as acquiring a lock, so this is not an elevated operation, just a destructive one.

Locks are keyed by workflow ALIAS, so a UUID argument is resolved to its alias
first: force-releasing a raw id deleted a key nothing had ever written and still
answered {"success": true}, leaving the real lock in place until its 300s TTL ran
out (HQ #1228).

When the response carries "released": false, no lock was held on that alias --
whatever is blocking you is not a lock under that name.`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 lock force-release my-wf`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/lock/force", alias)
			data, _, err := c.Do("DELETE", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			if forceReleaseReportedNoLock(data) {
				fmt.Fprintf(cmd.ErrOrStderr(),
					"# note: no lock was held on %s, so nothing was released\n", alias)
			}
			return output.RawJSON(data)
		},
	}
}

// Older backends answer a bare {"success": true} for every outcome, so an absent
// `released` field means "cannot tell" and is NOT reported as an empty release.
func forceReleaseReportedNoLock(data json.RawMessage) bool {
	var ack struct {
		Released *bool `json:"released"`
	}
	if err := json.Unmarshal(data, &ack); err != nil {
		return false
	}
	return ack.Released != nil && !*ack.Released
}

func makeWfv2AutosaveCmd() *cobra.Command {
	var bodyFlag string
	var lockToken string
	var lastKnownVersion int

	cmd := &cobra.Command{
		Use:   "autosave <id>",
		Short: "Save partial v2 workflow edits with conflict detection",
		Long: `Partial save. Pass any subset of fields in --body. Provide --lock-token
to assert ownership and --last-known-version for optimistic concurrency.

The API returns 409 if lastKnownVersion is stale.`,
		Example: `  altscore workflows-v2 autosave <id> --lock-token $TOKEN --body '{"label":"Renamed"}'
  altscore workflows-v2 autosave <id> --lock-token $TOKEN --last-known-version 3 --body '{"nodes":[...],"edges":[...]}'`,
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
			if lockToken != "" || lastKnownVersion > 0 {
				var m map[string]any
				if len(body) == 0 {
					m = map[string]any{}
				} else if err := json.Unmarshal(body, &m); err != nil {
					return fmt.Errorf("invalid JSON body: %w", err)
				}
				if lockToken != "" {
					m["lockToken"] = lockToken
				}
				if lastKnownVersion > 0 {
					m["lastKnownVersion"] = lastKnownVersion
				}
				body, err = json.Marshal(m)
				if err != nil {
					return fmt.Errorf("re-encode body: %w", err)
				}
			}
			if err := validateWorkflowV2Body(&body); err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/autosave", args[0])
			data, _, err := c.Do("PUT", "borrower_central", path, body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	cmd.Flags().StringVar(&lockToken, "lock-token", "", "lockToken from lock acquire")
	cmd.Flags().IntVar(&lastKnownVersion, "last-known-version", 0, "version the client last saw (optimistic concurrency)")
	return cmd
}

func makeWfv2UpdateMappingCmd() *cobra.Command {
	var nodeID string
	var previous string
	var newName string

	cmd := &cobra.Command{
		Use:     "update-mapping <id>",
		Short:   "Update a node's variable mapping",
		Long:    `Rename a variable referenced by a node's input mapping. Use --new "" (empty) to clear the mapping.`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 update-mapping <id> --node-id task_a --previous oldVar --new newVar`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if nodeID == "" || previous == "" {
				return fmt.Errorf("--node-id and --previous are required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			// This handler's model declares snake_case keys only, unlike the rest of v2, so
			// camelCase 400s with "field required".
			body := map[string]any{
				"node_id":                nodeID,
				"previous_variable_name": previous,
			}
			if cmd.Flags().Changed("new") {
				body["new_variable_name"] = newName
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/update_mapping_workflow", args[0])
			data, _, err := c.Do("PUT", "borrower_central", path, json.RawMessage(raw))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&nodeID, "node-id", "", "node whose mapping is being updated (required)")
	cmd.Flags().StringVar(&previous, "previous", "", "previous variable name (required)")
	cmd.Flags().StringVar(&newName, "new", "", "new variable name (omit to clear)")
	return cmd
}

func makeWfv2ResolveMappingsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "resolve-mappings <id>",
		Short:   "Auto-resolve variable mappings for a v2 workflow",
		Long:    `Smart-mapping pass: attempts to wire up unresolved input mappings based on available task outputs.`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 resolve-mappings <id>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/resolve-mappings", args[0])
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2VersionsCmd() *cobra.Command {
	var page int
	var limit int
	var includeChanges bool

	cmd := &cobra.Command{
		Use:   "versions <alias-or-id>",
		Short: "List version history for a v2 workflow",
		Long: `List version history for a v2 workflow.

Accepts either a workflow alias or a UUID. The backend versions endpoint is
alias-only (` + "`/v2/workflows/{alias}/versions`" + `); the CLI auto-resolves
a UUID to its alias via ` + "`GET /v2/workflows/{id}`" + ` first.`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 versions my-wf --include-changes --limit 20`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			q := url.Values{}
			if page > 0 {
				q.Set("page", strconv.Itoa(page))
			}
			if limit > 0 {
				q.Set("limit", strconv.Itoa(limit))
			}
			if includeChanges {
				q.Set("includeChanges", "true")
			}
			path := fmt.Sprintf("/v2/workflows/%s/versions", alias)
			if encoded := q.Encode(); encoded != "" {
				path += "?" + encoded
			}
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().IntVar(&page, "page", 0, "page (1-indexed)")
	cmd.Flags().IntVar(&limit, "limit", 0, "page size")
	cmd.Flags().BoolVar(&includeChanges, "include-changes", false, "include per-version diff summaries")
	return cmd
}

func makeWfv2GetVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get-version <alias-or-id> <version>",
		Short: "Fetch a specific v2 workflow version",
		Long: `<version> is a version number, or "latest" for the HIGHEST version of any
status: the open DRAFT when there is one, which is what the builder shows but
not what a live run of the alias executes (that is the ACTIVE version; see
'versions' for each version's status). A published version carries
config.entityPins, the entity versions its runs read; 'pins' prints them.`,
		Args: cobra.ExactArgs(2),
		Example: `  altscore workflows-v2 get-version my-wf latest
  altscore workflows-v2 get-version my-wf 3`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/%s", alias, args[1])
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2ExecutionsCmd() *cobra.Command {
	var filters []string
	var page int
	var perPage int
	var sortBy string
	var sortDirection string
	var search string

	cmd := &cobra.Command{
		Use:   "executions <id>",
		Short: "List executions for a v2 workflow",
		Long: `List executions for a v2 workflow.

Each item is the internal v2 execution record: the End node's results sit under
output.standard_output and output.custom_output. Integrations read the same run
as output and customOutput from 'altscore executions get-output <executionId>'
(GET /v1/executions/{id}/output).`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 executions <id> --per-page 20 --sort-by createdAt --sort-direction desc`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			q := url.Values{}
			for _, f := range filters {
				k, v, ok := splitFilter(f)
				if !ok {
					return fmt.Errorf("invalid --filter %q (expected key=value)", f)
				}
				q.Set(k, v)
			}
			if search != "" {
				q.Set("search", search)
			}
			if page > 0 {
				q.Set("page", strconv.Itoa(page))
			}
			if perPage > 0 {
				q.Set("per-page", strconv.Itoa(perPage))
			}
			if sortBy != "" {
				q.Set("sort-by", sortBy)
			}
			if sortDirection != "" {
				q.Set("sort-direction", sortDirection)
			}
			path := fmt.Sprintf("/v2/workflows/%s/executions", args[0])
			if encoded := q.Encode(); encoded != "" {
				path += "?" + encoded
			}
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringArrayVar(&filters, "filter", nil, "key=value filter (repeatable)")
	cmd.Flags().StringVar(&search, "search", "", "free-text search")
	cmd.Flags().IntVar(&page, "page", 0, "page (1-indexed)")
	cmd.Flags().IntVar(&perPage, "per-page", 0, "page size")
	cmd.Flags().StringVar(&sortBy, "sort-by", "", "field to sort by")
	cmd.Flags().StringVar(&sortDirection, "sort-direction", "", `"asc" or "desc"`)
	return cmd
}

func splitFilter(f string) (string, string, bool) {
	for i := 0; i < len(f); i++ {
		if f[i] == '=' {
			return f[:i], f[i+1:], true
		}
	}
	return "", "", false
}

func makeWfv2ScheduleGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "schedule",
		Short: "Manage v2 workflow schedules",
		Long: `Create, update, delete, and inspect cron-based schedules. Use 'preview'
and 'validate' to dry-run a cron expression before saving it.`,
	}
	group.AddCommand(makeWfv2ScheduleGetCmd())
	group.AddCommand(makeWfv2ScheduleCreateCmd())
	group.AddCommand(makeWfv2ScheduleUpdateCmd())
	group.AddCommand(makeWfv2ScheduleDeleteCmd())
	group.AddCommand(makeWfv2SchedulePreviewCmd())
	group.AddCommand(makeWfv2ScheduleValidateCmd())
	return group
}

func makeWfv2ScheduleGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "get <id>",
		Short:   "Get the schedule config for a v2 workflow",
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 schedule get <id>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/schedules", args[0])
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2ScheduleCreateCmd() *cobra.Command {
	var bodyFlag string
	var alsoDraft bool
	cmd := &cobra.Command{
		Use:   "create <id>",
		Short: "Create a schedule for a v2 workflow",
		Long: `Body should contain "schedule" and/or "scheduleBatch" objects with
cron + utcDeltaHours (range -12..14). At least one is required.

A schedule is per VERSION and only the ACTIVE one runs. Saved on the ACTIVE while a draft
is open, the draft keeps its own copy and publishing it brings that copy back: the
command warns on stderr, and --also-draft saves the same schedule on the draft too.`,
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 schedule create <id> --body '{"schedule":{"cron":"0 9 * * *","utcDeltaHours":-5}}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/schedules", args[0])
			data, _, err := c.Do("POST", "borrower_central", path, body)
			if err != nil {
				return err
			}
			followUpOpenDraft(c, args[0], alsoDraft, cmd.ErrOrStderr(), func(draftID string) error {
				// PUT, not POST: on a draft that already has a schedule it is the same write.
				_, _, err := c.Do("PUT", "borrower_central", fmt.Sprintf("/v2/workflows/%s/schedules", draftID), body)
				return err
			})
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	addAlsoDraftFlag(cmd, &alsoDraft)
	return cmd
}

func makeWfv2ScheduleUpdateCmd() *cobra.Command {
	var bodyFlag string
	var alsoDraft bool
	cmd := &cobra.Command{
		Use:     "update <id>",
		Short:   "Update a schedule for a v2 workflow",
		Args:    cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 schedule update <id> --body '{"schedule":{"cron":"*/15 * * * *","utcDeltaHours":0}}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/schedules", args[0])
			data, _, err := c.Do("PUT", "borrower_central", path, body)
			if err != nil {
				return err
			}
			followUpOpenDraft(c, args[0], alsoDraft, cmd.ErrOrStderr(), func(draftID string) error {
				_, _, err := c.Do("PUT", "borrower_central", fmt.Sprintf("/v2/workflows/%s/schedules", draftID), body)
				return err
			})
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	addAlsoDraftFlag(cmd, &alsoDraft)
	return cmd
}

func makeWfv2ScheduleDeleteCmd() *cobra.Command {
	var deleteIndividual bool
	var deleteBatch bool
	var alsoDraft bool

	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete the schedule and/or batch schedule for a v2 workflow",
		Long:  `At least one of --individual or --batch must be set.`,
		Args:  cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 schedule delete <id> --individual
  altscore workflows-v2 schedule delete <id> --batch
  altscore workflows-v2 schedule delete <id> --individual --batch`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !deleteIndividual && !deleteBatch {
				return fmt.Errorf("at least one of --individual or --batch is required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			body := map[string]bool{}
			if deleteIndividual {
				body["deleteSchedule"] = true
			}
			if deleteBatch {
				body["deleteScheduleBatch"] = true
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			path := fmt.Sprintf("/v2/workflows/%s/schedules", args[0])
			data, _, err := c.Do("DELETE", "borrower_central", path, json.RawMessage(raw))
			if err != nil {
				return err
			}
			followUpOpenDraft(c, args[0], alsoDraft, cmd.ErrOrStderr(), func(draftID string) error {
				_, _, err := c.Do("DELETE", "borrower_central", fmt.Sprintf("/v2/workflows/%s/schedules", draftID), json.RawMessage(raw))
				return err
			})
			return output.RawJSON(data)
		},
	}

	cmd.Flags().BoolVar(&deleteIndividual, "individual", false, "delete the individual schedule")
	cmd.Flags().BoolVar(&deleteBatch, "batch", false, "delete the batch schedule")
	addAlsoDraftFlag(cmd, &alsoDraft)
	return cmd
}

func makeWfv2SchedulePreviewCmd() *cobra.Command {
	var cron string
	var utcDelta int
	var count int

	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Preview the next runs for a cron expression",
		Long:  `No workflow context required. Use to dry-run a cron + utcDeltaHours combination.`,
		Example: `  altscore workflows-v2 schedule preview --cron "0 9 * * *" --utc-delta -5
  altscore workflows-v2 schedule preview --cron "*/15 * * * *" --utc-delta 0 --count 10`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cron == "" {
				return fmt.Errorf("--cron is required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			body := map[string]any{
				"cron":          cron,
				"utcDeltaHours": utcDelta,
			}
			if count > 0 {
				body["count"] = count
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			data, _, err := c.Do("POST", "borrower_central", "/v2/workflows/schedules/preview", json.RawMessage(raw))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&cron, "cron", "", "cron expression (required)")
	cmd.Flags().IntVar(&utcDelta, "utc-delta", 0, "UTC delta hours (-12 to 14)")
	cmd.Flags().IntVar(&count, "count", 0, "number of upcoming runs to return")
	return cmd
}

func makeWfv2ScheduleValidateCmd() *cobra.Command {
	var cron string
	var utcDelta int
	var count int

	cmd := &cobra.Command{
		Use:     "validate",
		Short:   "Validate a cron expression and preview runs",
		Example: `  altscore workflows-v2 schedule validate --cron "0 9 * * *" --utc-delta -5`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cron == "" {
				return fmt.Errorf("--cron is required")
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			body := map[string]any{
				"cron":          cron,
				"utcDeltaHours": utcDelta,
			}
			if count > 0 {
				body["count"] = count
			}
			raw, err := json.Marshal(body)
			if err != nil {
				return fmt.Errorf("encode body: %w", err)
			}
			data, _, err := c.Do("POST", "borrower_central", "/v2/workflows/schedules/validate", json.RawMessage(raw))
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&cron, "cron", "", "cron expression (required)")
	cmd.Flags().IntVar(&utcDelta, "utc-delta", 0, "UTC delta hours (-12 to 14)")
	cmd.Flags().IntVar(&count, "count", 0, "preview run count")
	return cmd
}

func makeWfv2ExportCmd() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "export <id>",
		Short: "Export a v2 workflow as a JSON bundle, or as an apply-ready flat spec",
		Long: `Returns a bundle including the workflow plus its tasks, evaluation rules,
scorecards, rule trees, and mapping tables. Suitable for piping to a file:

  altscore workflows-v2 export <id> > workflow.json

--format controls the output shape:

  bundle (default)   The raw export bundle: separate .workflow, .tasks[],
                     .evaluationRules[], .scorecards[], .ruleTrees[],
                     .mappingTables[]. Consumed by 'workflows-v2 import'.

  apply-spec         A FLAT spec that 'workflows-v2 apply' accepts directly.
                     Each graph node is emitted with its backing task body
                     inlined (sourcesConfig, scorecardConfig, endConfig, etc.),
                     plus type + label + a stable spec-local 'ref'. Top-level
                     alias / label / description / category / customVariables /
                     inputVariables / edges are carried over. Edges preserve
                     sourceHandle. Pipe it straight back into apply:

                       altscore workflows-v2 export <id> --format apply-spec \
                         | altscore workflows-v2 apply

  outline            What a sibling or a parent needs, a few KB: alias, label,
                     inputVariables (type, required, title, default),
                     customVariables (name -> type), nodes (ref, type, label),
                     edges, and each end node's outputJson keys. Read a
                     workflow's shape with this; export apply-spec only to
                     change it.

REFS (apply-spec): a task the CLI applied carries its original spec-local ref
as specRef, and that is what each node's 'ref' becomes, so applying the export
back reports every task unchanged. A task authored in the Hub has no specRef
and falls back to its server alias (slug-NNNNNN) as the ref; applying that
creates a fresh task under a new alias. Edge endpoints are mapped from node ids
to refs; node positions are kept, so apply leaves the canvas as it was.`,
		Args: cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 export <id> > my-wf.json
  altscore workflows-v2 export <id> --format apply-spec > spec.json
  altscore workflows-v2 export <id> --format apply-spec | altscore workflows-v2 apply

  # A workflow's shape only: inputs, graph, variables, end output keys
  altscore workflows-v2 export <id> --format outline`,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch format {
			case "bundle", "apply-spec", "outline":
			default:
				return fmt.Errorf("--format must be \"bundle\", \"apply-spec\" or \"outline\", got %q", format)
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/export", args[0])
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			if format == "bundle" {
				return output.RawJSON(data)
			}
			spec, err := bundleToApplySpec(data, refFromSpecRef)
			if err != nil {
				return err
			}
			if format == "outline" {
				return output.JSON(applySpecOutline(spec))
			}
			out, err := json.Marshal(spec)
			if err != nil {
				return fmt.Errorf("encode apply-spec: %w", err)
			}
			return output.RawJSON(json.RawMessage(out))
		},
	}
	cmd.Flags().StringVar(&format, "format", "bundle", `output shape: "bundle" (raw export), "apply-spec" (flat spec for 'apply') or "outline" (inputs, graph, variables, end output keys; a few KB)`)
	return cmd
}

type wfv2ExecHeaders struct {
	tags               string
	test               bool
	testTaskID         string
	testTimeoutSeconds int
	storeLogs          string
	executionMode      string
	testFiles          testFileFlags
	// X-Test-Documents, filled by resolveTestFiles once the files are uploaded.
	testDocuments string
}

func (h wfv2ExecHeaders) asMap() map[string]string {
	out := map[string]string{}
	// borrower-central sets is_test=true when the "test" tag is present, which forces
	// is_billable=false. Side effects still run: this is not a dry run.
	tags := h.tags
	if h.test {
		tags = ensureTestTag(tags)
	}
	if tags != "" {
		out["X-Tags"] = tags
	}
	if h.testTaskID != "" {
		out["X-Test-Task-Id"] = h.testTaskID
	}
	if h.testDocuments != "" {
		out["X-Test-Documents"] = h.testDocuments
	}
	if h.testTimeoutSeconds > 0 {
		out["X-Test-Timeout-Seconds"] = strconv.Itoa(h.testTimeoutSeconds)
	}
	if h.storeLogs != "" {
		out["X-Store-Logs"] = h.storeLogs
	}
	if h.executionMode != "" {
		out["X-Execution-Mode"] = h.executionMode
	}
	return out
}

func bindExecHeaderFlags(cmd *cobra.Command, h *wfv2ExecHeaders) {
	cmd.Flags().StringVar(&h.tags, "tags", "", "comma-separated tags (X-Tags)")
	cmd.Flags().BoolVar(&h.test, "test", false, "mark the execution as test: non-billable and hidden from metrics/default lists (injects the 'test' tag). Side effects still run -- not a dry run.")
	cmd.Flags().StringVar(&h.testTaskID, "test-task-id", "", "X-Test-Task-Id -- test a SINGLE task/node in isolation (distinct from --test, which marks the whole run)")
	cmd.Flags().IntVar(&h.testTimeoutSeconds, "test-timeout-seconds", 0, "X-Test-Timeout-Seconds (single-task test harness)")
	bindTestFileFlags(cmd, &h.testFiles, "<document>=<path>: with --test-task-id on an http node, send a local file as that declared document (X-Test-Documents; repeatable)")
	cmd.Flags().StringVar(&h.storeLogs, "store-logs", "", `X-Store-Logs ("true"/"false")`)
	cmd.Flags().StringVar(&h.executionMode, "execution-mode", "", `X-Execution-Mode ("sync"/"async")`)
}

// Matching is on the exact "test" element, so "parity-test" or "testing" do NOT trigger it.
func ensureTestTag(csv string) string {
	if csv == "" {
		return "test"
	}
	for _, t := range strings.Split(csv, ",") {
		if strings.TrimSpace(t) == "test" {
			return csv
		}
	}
	return csv + ",test"
}

type wfv2WaitFlags struct {
	wait         bool
	timeout      time.Duration
	pollInterval time.Duration
}

func bindWaitFlags(cmd *cobra.Command, w *wfv2WaitFlags) {
	cmd.Flags().BoolVar(&w.wait, "wait", false, "submit async, then poll until the execution reaches a terminal state")
	cmd.Flags().DurationVar(&w.timeout, "timeout", 5*time.Minute, "total deadline for --wait polling")
	cmd.Flags().DurationVar(&w.pollInterval, "poll-interval", 2*time.Second, "interval between poll calls when --wait is set")
}

// Source of truth: ExecutionStatus in app/model/workflows_v2/workflow_execution.py.
var terminalExecutionStatuses = map[string]bool{
	"completed": true,
	"failed":    true,
	"cancelled": true,
	"timed_out": true,
}

var failureExecutionStatuses = map[string]bool{
	"failed":    true,
	"cancelled": true,
	"timed_out": true,
}

// A timeout returns (nil, "", *ExitCodeError{2}).
func pollExecutionWait(c *client.Client, workflowID, executionID string, w wfv2WaitFlags, verbose bool, stderr io.Writer) (json.RawMessage, string, error) {
	if w.pollInterval <= 0 {
		w.pollInterval = 2 * time.Second
	}
	if w.timeout <= 0 {
		w.timeout = 5 * time.Minute
	}

	path := fmt.Sprintf("/v2/workflows/%s/executions/%s", workflowID, executionID)
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	deadline := time.After(w.timeout)
	prevNodeStatuses := map[string]string{}
	transientFailures := 0

	// Do an immediate first poll so very-short runs don't burn pollInterval.
	for {
		data, _, err := c.Do("GET", "borrower_central", path, nil)
		if err != nil {
			transientFailures++
			if transientFailures > 1 {
				return nil, "", fmt.Errorf("poll %s failed: %w", path, err)
			}
			if verbose {
				fmt.Fprintf(stderr, "# poll error (transient, will retry once): %v\n", err)
			}
		} else {
			transientFailures = 0
			status := extractExecutionStatus(data)
			if verbose {
				printNodeStatusTransitions(stderr, data, prevNodeStatuses)
			}
			if terminalExecutionStatuses[status] {
				return data, status, nil
			}
		}

		select {
		case <-deadline:
			return nil, "", &ExitCodeError{
				Code: 2,
				Err:  fmt.Errorf("timed out after %s waiting for execution %s", w.timeout, executionID),
			}
		case <-ticker.C:
		}
	}
}

// Returns "" when the field is missing, so the loop keeps polling instead of crashing.
func extractExecutionStatus(data json.RawMessage) string {
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return ""
	}
	if s, ok := env["status"].(string); ok {
		return s
	}
	// Some wrappers nest the payload under "data".
	if inner, ok := env["data"].(map[string]any); ok {
		if s, ok := inner["status"].(string); ok {
			return s
		}
	}
	return ""
}

// Missing or differently-shaped data is silently ignored.
func extractNodeStatuses(data json.RawMessage) map[string]string {
	out := map[string]string{}
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return out
	}
	collect := func(root map[string]any) {
		for _, key := range []string{"nodes", "taskExecutions", "tasks", "nodeExecutions"} {
			raw, ok := root[key]
			if !ok {
				continue
			}
			arr, ok := raw.([]any)
			if !ok {
				continue
			}
			for _, item := range arr {
				node, ok := item.(map[string]any)
				if !ok {
					continue
				}
				id := ""
				for _, idKey := range []string{"nodeId", "id", "taskId", "taskAlias"} {
					if v, ok := node[idKey].(string); ok && v != "" {
						id = v
						break
					}
				}
				if id == "" {
					continue
				}
				status, _ := node["status"].(string)
				out[id] = status
			}
		}
	}
	collect(env)
	if inner, ok := env["data"].(map[string]any); ok {
		collect(inner)
	}
	return out
}

func printNodeStatusTransitions(stderr io.Writer, data json.RawMessage, prev map[string]string) {
	curr := extractNodeStatuses(data)
	if len(curr) == 0 {
		return
	}
	ids := make([]string, 0, len(curr))
	for id := range curr {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ts := time.Now().Format(time.RFC3339)
	for _, id := range ids {
		newStatus := curr[id]
		oldStatus, seen := prev[id]
		if !seen {
			oldStatus = "-"
		}
		if oldStatus != newStatus {
			fmt.Fprintf(stderr, "[%s] %s %s -> %s\n", ts, id, oldStatus, newStatus)
		}
	}
	for id, status := range curr {
		prev[id] = status
	}
}

func extractFailureDetail(data json.RawMessage) (failedNodeID, reason string) {
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return "", ""
	}
	pick := func(root map[string]any) {
		if failedNodeID == "" {
			if v, ok := root["failedNodeId"].(string); ok {
				failedNodeID = v
			}
		}
		if reason == "" {
			if v, ok := root["failureReason"].(string); ok {
				reason = v
			}
		}
		if reason == "" {
			if errObj, ok := root["error"].(map[string]any); ok {
				if m, ok := errObj["message"].(string); ok {
					reason = m
				}
			}
		}
	}
	pick(env)
	if inner, ok := env["data"].(map[string]any); ok {
		pick(inner)
	}
	return failedNodeID, reason
}

// The workflow version an execution actually ran, which is the only id its record answers
// under (GET /v2/workflows/{workflowId}/executions/{id} 404s for any other). An alias is
// resolved server-side -- `latest` is the ACTIVE version for a live run and the highest
// version, the open DRAFT, for a test run -- and the async response names only the
// executionId, so the run's own record says: the sync response's workflowId, else the v1
// mirror every v2 run writes before the response (GET /v1/executions/{id}). "" when
// neither answers.
// BC prefixes the execution id of a single-node test (execute_workflow.py).
const singleNodeTestExecutionPrefix = "test-"

func executionWorkflowID(c clientDoer, submitResp json.RawMessage, executionID string) string {
	if id := jsonStringField(submitResp, "workflowId"); id != "" {
		return id
	}
	// A single-node test (--test-task-id) is stored under its own id: BC saves it
	// with workflowId = executionId = "test-<uuid>", and before it said so in the
	// async answer the poll used the real workflow id and got a 404.
	if strings.HasPrefix(executionID, singleNodeTestExecutionPrefix) {
		return executionID
	}
	data, _, err := c.Do("GET", "borrower_central", "/v1/executions/"+url.PathEscape(executionID), nil)
	if err != nil {
		return ""
	}
	return jsonStringField(data, "workflowId")
}

// A top-level string field, or the same field under a "data" wrapper.
func jsonStringField(data json.RawMessage, key string) string {
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return ""
	}
	if s, ok := env[key].(string); ok && s != "" {
		return s
	}
	if inner, ok := env["data"].(map[string]any); ok {
		if s, ok := inner[key].(string); ok {
			return s
		}
	}
	return ""
}

// workflowID is the caller's guess, used only when the run's record names none: the
// exact id for 'execute <uuid>', "" whenever the server resolved an alias.
func runExecuteWithOptionalWait(
	c *client.Client,
	stdout, stderr io.Writer,
	submitResp json.RawMessage,
	workflowID string,
	wait wfv2WaitFlags,
	verbose bool,
) error {
	if !wait.wait {
		return output.RawJSON(submitResp)
	}

	executionID := extractExecutionID(submitResp)
	if executionID == "" {
		return fmt.Errorf("--wait: could not find executionId in submit response (got %d bytes)", len(submitResp))
	}

	ran := executionWorkflowID(c, submitResp, executionID)
	if ran == "" {
		ran = workflowID
	}
	if ran == "" {
		return fmt.Errorf("--wait: execution %s was submitted, but neither the response nor GET /v1/executions/%s names the workflow version it ran, so it cannot be polled; follow it with 'altscore executions get %s'",
			executionID, executionID, executionID)
	}
	if verbose && workflowID != "" && ran != workflowID {
		fmt.Fprintf(stderr, "# the server ran workflow version %s, not %s\n", ran, workflowID)
	}
	workflowID = ran

	if verbose {
		fmt.Fprintf(stderr, "# polling /v2/workflows/%s/executions/%s every %s (timeout %s)\n",
			workflowID, executionID, wait.pollInterval, wait.timeout)
	}

	finalData, status, err := pollExecutionWait(c, workflowID, executionID, wait, verbose, stderr)
	if err != nil {
		return err
	}

	if err := output.RawJSON(finalData); err != nil {
		return err
	}

	if failureExecutionStatuses[status] {
		failedNode, reason := extractFailureDetail(finalData)
		if failedNode != "" || reason != "" {
			fmt.Fprintf(stderr, "execution %s ended in %s", executionID, status)
			if failedNode != "" {
				fmt.Fprintf(stderr, " at node %s", failedNode)
			}
			if reason != "" {
				fmt.Fprintf(stderr, ": %s", reason)
			}
			fmt.Fprintln(stderr)
		}
		return &ExitCodeError{Code: 1, Err: fmt.Errorf("execution %s ended with status %s", executionID, status)}
	}
	return nil
}

func extractExecutionID(data json.RawMessage) string {
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return ""
	}
	pull := func(root map[string]any) string {
		for _, k := range []string{"executionId", "execution_id", "id"} {
			if v, ok := root[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	if id := pull(env); id != "" {
		return id
	}
	if inner, ok := env["data"].(map[string]any); ok {
		return pull(inner)
	}
	return ""
}

func makeWfv2ExecuteCmd() *cobra.Command {
	var bodyFlag string
	var inputFiles []string
	var skipStatusCheck bool
	headers := wfv2ExecHeaders{}
	wait := wfv2WaitFlags{}

	cmd := &cobra.Command{
		Use:   "execute <id>",
		Short: "Execute a v2 workflow by ID",
		Long: `Execute a v2 workflow by ID. Pass workflow input as --body.

The version you target by ID runs its full graph faithfully regardless of
status -- a DRAFT executes every node exactly like an ACTIVE one. Status only
governs which version the ALIAS serves (the alias resolves to the latest ACTIVE
version), so executing a DRAFT by ID is the supported way to TEST a version
before publishing it as the alias default -- you never have to publish untested
work to run it.

By default an informational note still prints to stderr when the targeted
version isn't ACTIVE, so you know you're exercising a non-default version.
Pass --skip-status-check to silence it.

Use --execution-mode sync (default) or async.

Pass --wait to submit async and poll until the execution reaches a terminal
state. Honors --timeout (default 5m) and --poll-interval (default 2s). On
--verbose prints per-node status transitions to stderr. Exits 0 on completed,
1 on failed/cancelled/timed_out, 2 on the local --timeout firing. --wait prints
the internal v2 execution record (End results under output.standard_output and
output.custom_output); integrations read the same run as output and customOutput
from 'altscore executions get-output <executionId>'.`,
		Example: `  altscore workflows-v2 execute <id> --body '{"borrower_id":"abc"}'
  altscore workflows-v2 execute <id> --body '{...}' --execution-mode async --tags smoke
  altscore workflows-v2 execute <id> --body '{...}' --wait --timeout 10m
  # a file input (format file-ref): uploads the file and sets its reference
  altscore workflows-v2 execute <id> --input-file matriz=./matriz.xlsx --body '{"cedula":"..."}' --test --wait
  # test one http node with a local file in place of its declared document
  altscore workflows-v2 execute <id> --test-task-id <task id> --test-file cedula=./foto.jpg`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBodyOrEmpty(bodyFlag, append(append([]string{}, inputFiles...), headers.testFiles.localPaths()...))
			if err != nil {
				return err
			}
			// Test files are checked before --input-file uploads anything.
			if err := checkSingleNodeTestFiles(headers.testFiles, headers.testTaskID); err != nil {
				return err
			}
			if body, err = withInputFiles(c, body, inputFiles, cmd.ErrOrStderr()); err != nil {
				return err
			}
			if headers.testDocuments, err = testDocumentsHeader(c, headers.testFiles, headers.testTaskID, cmd.ErrOrStderr()); err != nil {
				return err
			}
			if !skipStatusCheck {
				warnIfNotActive(cmd.OutOrStderr(), c, args[0])
			}
			// --wait implies async: a sync submit would race the HTTP timeout against the poll loop.
			if wait.wait && !cmd.Flags().Changed("execution-mode") {
				headers.executionMode = "async"
			}
			path := fmt.Sprintf("/v2/workflows/%s/execute", args[0])
			useSyncExecuteTimeout(c, headers.executionMode)
			data, _, err := c.DoWithHeaders("POST", "borrower_central", path, body, headers.asMap())
			if err != nil {
				return explainExecuteTimeout(err, args[0])
			}
			// BC runs a non-UUID argument as alias@latest, whose version it picks itself.
			ranID := ""
			if uuidPattern.MatchString(args[0]) {
				ranID = args[0]
			}
			return runExecuteWithOptionalWait(c, cmd.OutOrStdout(), cmd.OutOrStderr(), data, ranID, wait, flagVerbose)
		},
	}

	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	cmd.Flags().StringArrayVar(&inputFiles, "input-file", nil, "<input>=<path>: upload a local file and pass its reference as that file input (repeatable; with it, pipe a body only with --body -)")
	cmd.Flags().BoolVar(&skipStatusCheck, "skip-status-check", false, "silence the informational note printed when the targeted version isn't ACTIVE")
	bindExecHeaderFlags(cmd, &headers)
	bindWaitFlags(cmd, &wait)
	return cmd
}

// Informational only: node execution is never gated by status, so the note just
// flags that this isn't the version the alias serves. A failed GET skips it.
func warnIfNotActive(stderr io.Writer, c *client.Client, idOrAlias string) {
	data, _, err := c.Do("GET", "borrower_central", "/v2/workflows/"+idOrAlias, nil)
	if err != nil {
		return
	}
	var wf map[string]any
	if err := json.Unmarshal(data, &wf); err != nil {
		return
	}
	status, _ := wf["status"].(string)
	if status == "" || status == "ACTIVE" {
		return
	}
	switch status {
	case "DRAFT":
		fmt.Fprintf(stderr, "# note: workflow %s is in DRAFT status -- it executes the full graph faithfully (a real pre-publish test run); it just isn't the version the alias serves until you publish it.\n", idOrAlias)
	case "ARCHIVED":
		fmt.Fprintf(stderr, "# note: workflow %s is ARCHIVED -- it still executes faithfully, but it's a retired version; the alias serves the current ACTIVE one.\n", idOrAlias)
	default:
		fmt.Fprintf(stderr, "# note: workflow %s status is %q (not ACTIVE) -- it executes faithfully; it just isn't the version the alias serves.\n", idOrAlias, status)
	}
}

func makeWfv2ExecuteByAliasCmd() *cobra.Command {
	var bodyFlag string
	var inputFiles []string
	headers := wfv2ExecHeaders{}
	wait := wfv2WaitFlags{}

	cmd := &cobra.Command{
		Use:   "execute-by-alias <alias> [version]",
		Short: "Execute a v2 workflow by alias (version defaults to latest)",
		Long: `The <version> argument is optional and defaults to "latest". The server
resolves it: a live run executes the ACTIVE (published) version, and fails
when the alias has none; a test run (--test) executes the highest version,
which is the open DRAFT when there is one. Pass a version number to run that
exact version.

Pass --wait to submit async and poll until the execution reaches a terminal
state. It polls the workflow version the server actually ran, read from the
run's own record, so a DRAFT open over the ACTIVE version does not matter.
Honors --timeout (default 5m) and --poll-interval (default 2s). On
--verbose prints per-node status transitions to stderr. Exits 0 on completed,
1 on failed/cancelled/timed_out, 2 on the local --timeout firing. --wait prints
the internal v2 execution record (End results under output.standard_output and
output.custom_output); integrations read the same run as output and customOutput
from 'altscore executions get-output <executionId>'.`,
		Args: cobra.RangeArgs(1, 2),
		Example: `  altscore workflows-v2 execute-by-alias my-wf --body '{...}'
  altscore workflows-v2 execute-by-alias my-wf latest --body '{...}' --wait
  altscore workflows-v2 execute-by-alias my-wf 3 --body '{...}' --wait
  altscore workflows-v2 execute-by-alias my-wf --input-file matriz=./matriz.xlsx --body '{...}' --test --wait`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBodyOrEmpty(bodyFlag, append(append([]string{}, inputFiles...), headers.testFiles.localPaths()...))
			if err != nil {
				return err
			}
			// Test files are checked before --input-file uploads anything.
			if err := checkSingleNodeTestFiles(headers.testFiles, headers.testTaskID); err != nil {
				return err
			}
			if body, err = withInputFiles(c, body, inputFiles, cmd.ErrOrStderr()); err != nil {
				return err
			}
			if headers.testDocuments, err = testDocumentsHeader(c, headers.testFiles, headers.testTaskID, cmd.ErrOrStderr()); err != nil {
				return err
			}
			if wait.wait && !cmd.Flags().Changed("execution-mode") {
				headers.executionMode = "async"
			}
			version := "latest"
			if len(args) == 2 {
				version = args[1]
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/%s/execute", alias, version)
			useSyncExecuteTimeout(c, headers.executionMode)
			data, _, err := c.DoWithHeaders("POST", "borrower_central", path, body, headers.asMap())
			if err != nil {
				return explainExecuteTimeout(err, alias)
			}
			// No guess: GET /{alias}/latest is the highest version (the DRAFT), while a
			// live run of latest executes the ACTIVE one. The run's record says which.
			return runExecuteWithOptionalWait(c, cmd.OutOrStdout(), cmd.OutOrStderr(), data, "", wait, flagVerbose)
		},
	}

	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	cmd.Flags().StringArrayVar(&inputFiles, "input-file", nil, "<input>=<path>: upload a local file and pass its reference as that file input (repeatable; with it, pipe a body only with --body -)")
	bindExecHeaderFlags(cmd, &headers)
	bindWaitFlags(cmd, &wait)
	return cmd
}

func makeWfv2ExecuteBatchCmd() *cobra.Command {
	var bodyFlag string
	var test bool
	cmd := &cobra.Command{
		Use:   "execute-batch <id>",
		Short: "Batch-execute a v2 workflow",
		Long: `Body fields: inputs[], optional label, description, tags[], costCenter,
businessPriority (0-10), parallelExecutions (default 50), maxRetryAttempts
(default 3), continueOnFailures (default true), testMode + testTaskId.

Body shape note: 'inputs' is an array of objects, one per execution. A flat
sync-shape body like '{"borrower_id":"abc"}' (no top-level 'inputs') is
auto-wrapped as '{"inputs":[{"borrower_id":"abc"}]}' so it runs as a
single-element batch. Use 'workflows-v2 execute' for true single sync runs.

--test sets the body's testMode=true so the batch (and its child executions)
are non-billable and hidden from metrics; side effects still run.`,
		Args: cobra.ExactArgs(1),
		Example: `  altscore workflows-v2 execute-batch <id> --body '{"inputs":[{"borrower_id":"a"},{"borrower_id":"b"}],"label":"smoke"}'
  altscore workflows-v2 execute-batch <id> --body '{"inputs":[{"borrower_id":"a"}]}' --test`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			// Without inputs[] the API happily creates a no-op batch id -- a silent zombie.
			normalized, wrapped, err := normalizeBatchBody(body)
			if err != nil {
				return err
			}
			body = normalized
			if wrapped {
				fmt.Fprintf(cmd.OutOrStderr(),
					"# wrapped flat body as {\"inputs\":[<body>]} -- execute-batch needs an inputs[] array, one object per execution.\n")
			}
			if test {
				body, err = setBodyTestMode(body)
				if err != nil {
					return err
				}
			}
			path := fmt.Sprintf("/v2/workflows/%s/execute-batch", args[0])
			data, _, err := c.Do("POST", "borrower_central", path, body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	cmd.Flags().BoolVar(&test, "test", false, "set testMode=true on the batch: non-billable and hidden from metrics. Side effects still run -- not a dry run.")
	return cmd
}

// The batch endpoint's test signal is the body field testMode, not the X-Tags header.
func setBodyTestMode(body json.RawMessage) (json.RawMessage, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return body, fmt.Errorf("set testMode on execute-batch body: %w", err)
	}
	parsed["testMode"] = true
	out, err := json.Marshal(parsed)
	if err != nil {
		return body, fmt.Errorf("marshal execute-batch body with testMode: %w", err)
	}
	return json.RawMessage(out), nil
}

// Non-object bodies pass through untouched; the API rejects them.
func normalizeBatchBody(body json.RawMessage) (json.RawMessage, bool, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return body, false, nil
	}
	rawInputs, present := parsed["inputs"]
	if !present {
		wrapped, err := json.Marshal(map[string]any{"inputs": []any{parsed}})
		if err != nil {
			return body, false, fmt.Errorf("wrap flat execute-batch body: %w", err)
		}
		return json.RawMessage(wrapped), true, nil
	}
	inputs, ok := rawInputs.([]any)
	if !ok {
		return body, false, fmt.Errorf("execute-batch body 'inputs' must be an array of objects, got %T", rawInputs)
	}
	if len(inputs) == 0 {
		return body, false, fmt.Errorf("execute-batch body 'inputs' is empty -- nothing to execute")
	}
	return body, false, nil
}

func makeWfv2ExecuteBatchByAliasCmd() *cobra.Command {
	var bodyFlag string
	cmd := &cobra.Command{
		Use:     "execute-batch-by-alias <alias-or-id> <version>",
		Short:   "Batch-execute a v2 workflow by alias and version",
		Args:    cobra.ExactArgs(2),
		Example: `  altscore workflows-v2 execute-batch-by-alias my-wf latest --body '{"inputs":[...]}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/%s/execute-batch", alias, args[1])
			data, _, err := c.Do("POST", "borrower_central", path, body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	return cmd
}

func makeWfv2DownloadCmd() *cobra.Command {
	var bodyFlag string
	cmd := &cobra.Command{
		Use:     "download",
		Short:   "Generate a downloadable execution-output file",
		Long:    `Proxied to the high-memory output service. Pass GenerateOutputRequest as --body.`,
		Example: `  altscore workflows-v2 download --body '{...}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			data, _, err := c.Do("POST", "borrower_central", "/v2/workflows/download", body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	return cmd
}

func makeWfv2BatchGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "batch",
		Short: "Control a v2 execution batch (pause, continue, terminate, re-run its post-processing)",
	}
	group.AddCommand(makeWfv2BatchSignalCmd("pause", "Send a pause signal to a batch"))
	group.AddCommand(makeWfv2BatchSignalCmd("continue", "Resume a paused batch"))
	group.AddCommand(makeWfv2BatchSignalCmd("terminate", "Cancel a batch"))
	group.AddCommand(makeWfv2BatchPostProcessCmd())
	return group
}

func makeWfv2BatchSignalCmd(verb, short string) *cobra.Command {
	return &cobra.Command{
		Use:     fmt.Sprintf("%s <batch-id>", verb),
		Short:   short,
		Args:    cobra.ExactArgs(1),
		Example: fmt.Sprintf(`  altscore workflows-v2 batch %s <batch-id>`, verb),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v2/workflows/%s/%s", args[0], verb)
			data, _, err := c.Do("POST", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2SourcesStatusCmd() *cobra.Command {
	var status string
	var country string
	var search string
	var page int
	var perPage int
	var full bool
	var filters []string

	cmd := &cobra.Command{
		Use:   "sources-status",
		Short: "List every AltData source version an altdata-enrichment node can use, one compact row each",
		Long: `List the AltData source catalog that altdata-enrichment nodes reference.

` + sourceListingHelp,
		Example: `  # Every source version, compact (JSON on stdout, counts on stderr)
  altscore workflows-v2 sources-status
  altscore workflows-v2 sources-status --country ECU
  altscore workflows-v2 sources-status --search registry
  altscore workflows-v2 sources-status | jq -r '.[] | "\(.sourceId) \(.version) \(.name) \(.requiredInputs)"'

  # Then ONE source's field paths
  altscore altdata describe <sourceId>
  altscore altdata dictionary <sourceId>

  # Raw rows with outputSchema (hundreds of KB)
  altscore workflows-v2 sources-status --full --search registry`,
		RunE: func(cmd *cobra.Command, args []string) error {
			q, err := sourceFilterValues(filters, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			if status != "" {
				q.Set("status", status)
			}
			if country != "" {
				q.Set("country", country)
			}
			if search != "" {
				q.Set("search", search)
			}
			if len(q) == 0 && page == 0 && !full {
				fmt.Fprintln(cmd.ErrOrStderr(), "# the whole catalog is about 40 KB; --country <ISO3> or --search <word> narrows it to a few rows")
			}
			return sourceListing{filters: q, page: page, perPage: perPage, full: full}.run(c, cmd.ErrOrStderr())
		},
	}

	cmd.Flags().StringVar(&status, "status", "", "filter by status, comma-separated (stderr counts what it hid)")
	cmd.Flags().StringVar(&country, "country", "", "filter by the sourceId's country, comma-separated (never returns INT sources; stderr counts what it hid)")
	cmd.Flags().StringVar(&search, "search", "", "free-text search across sourceId, version and name")
	cmd.Flags().StringArrayVar(&filters, "filter", nil, "country, status or search as key=value, as in 'altdata sources' (id= and sourceId= are read as search)")
	cmd.Flags().IntVar(&page, "page", 0, "read this page only instead of every page")
	cmd.Flags().IntVar(&perPage, "per-page", 0, fmt.Sprintf("page size of the walk, or of --page (default %d)", defaultAltdataPerPage))
	cmd.Flags().BoolVar(&full, "full", false, "print the raw rows, outputSchema and stats included")
	return cmd
}

// A raw list item carries its whole graph; the compact row only says which workflow versions exist.
var wfv2CompactList = &CompactList{
	Fields: "id, alias, label, status, version, isLatest, updatedAt (one row per version)",
	Row:    compactWorkflowRow,
}

type compactWorkflow struct {
	ID        any `json:"id"`
	Alias     any `json:"alias"`
	Label     any `json:"label"`
	Status    any `json:"status"`
	Version   any `json:"version"`
	IsLatest  any `json:"isLatest"`
	UpdatedAt any `json:"updatedAt,omitempty"`
}

// A grouped item (--filter grouped=true) names id, alias and updatedAt primaryId, workflowAlias and lastModified.
func compactWorkflowRow(item map[string]any) any {
	return compactWorkflow{
		ID:        firstNonNull(item, "id", "primaryId"),
		Alias:     firstNonNull(item, "alias", "workflowAlias"),
		Label:     item["label"],
		Status:    item["status"],
		Version:   item["version"],
		IsLatest:  item["isLatest"],
		UpdatedAt: firstNonNull(item, "updatedAt", "lastModified"),
	}
}

func firstNonNull(item map[string]any, keys ...string) any {
	for _, k := range keys {
		if v := item[k]; v != nil {
			return v
		}
	}
	return nil
}

func makeWfv2ExternalSourcesStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "external-sources-status",
		Short:   "List direct-provider data sources",
		Example: `  altscore workflows-v2 external-sources-status`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, _, err := c.Do("GET", "borrower_central", "/v2/workflows/external-sources-status", nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2AIGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "ai",
		Short: "AI helpers for v2 workflow editing",
	}
	group.AddCommand(makeWfv2AISuggestMappingsCmd())
	return group
}

func makeWfv2AISuggestMappingsCmd() *cobra.Command {
	var bodyFlag string
	cmd := &cobra.Command{
		Use:   "suggest-mappings",
		Short: "Ask the LLM to suggest variable mappings",
		Long: `Body fields:
  fields: [{name, type?, description?, context?}]
  availableOutputs: [{source, type, label?, description?, taskAlias, outputName, nodeLabel?}]

Returns a list of suggested mappings. May return 503 if the LLM is not configured.`,
		Example: `  altscore workflows-v2 ai suggest-mappings --body '{"fields":[...],"availableOutputs":[...]}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			body, err := readBody(bodyFlag)
			if err != nil {
				return err
			}
			data, _, err := c.Do("POST", "borrower_central", "/v2/workflows/ai/suggest-mappings", body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "JSON body (or pipe via stdin)")
	return cmd
}

// A section argument wins over --full, as it does on the server.
func wfv2SchemaGuidePath(args []string, full bool) string {
	path := "/v1/meta/workflows-v2-schema"
	if len(args) == 0 {
		if full {
			return path + "?full=true"
		}
		return path
	}
	path += "?section=" + url.QueryEscape(args[0])
	if len(args) > 1 {
		path += "&type=" + url.QueryEscape(args[1])
	}
	return path
}

func makeWfv2SchemaGuideCmd() *cobra.Command {
	var full bool
	var search string
	cmd := &cobra.Command{
		Use:   "schema-guide [section] [type]",
		Short: "Canonical reference for v2 workflow shape (nodes, edges, tasks, examples, ...)",
		Long: `Fetch the canonical reference for v2 workflow construction from the
backend (/v1/meta/workflows-v2-schema).

With no argument it prints the INDEX: every section with a one-line summary
and its approximate token cost. Pick a section from there. The whole guide
is ~50k tokens and is only printed with --full.

  schema-guide                   the index (section names, summaries, sizes)
  schema-guide <section>         one section: nodes, edges, variables, mappings, composeSpec, ...
  schema-guide tasks             every task type, one row each; notes=false means fields only
  schema-guide tasks <type>      one task type: hand-written notes + introspected fields
                                 (a near miss such as "compute" resolves to the one type it can mean)
  schema-guide --search <word>   every place the whole guide mentions <word>, each with the
                                 command that prints its section (instead of --full | jq)
  schema-guide --full            everything at once (schema-guide tasks --full: the raw tasks section)`,
		Example: `  altscore workflows-v2 schema-guide
  altscore workflows-v2 schema-guide composeSpec
  altscore workflows-v2 schema-guide tasks
  altscore workflows-v2 schema-guide tasks deal
  altscore workflows-v2 schema-guide --search extraction`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if search != "" && len(args) > 0 {
				return fmt.Errorf("--search looks through the whole guide; drop the section argument (%s)", strings.Join(args, " "))
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			stderr := cmd.ErrOrStderr()
			if search != "" {
				data, _, err := c.Do("GET", "borrower_central", wfv2SchemaGuidePath(nil, true), nil)
				if err != nil {
					return err
				}
				matches, total, err := searchGuide(data, search, 25)
				if err != nil {
					return err
				}
				shown := ""
				if total > len(matches) {
					shown = fmt.Sprintf(", first %d shown; narrow the word for the rest", len(matches))
				}
				fmt.Fprintf(stderr, "# %d match(es) for %q in the guide%s. 'open' prints the section holding each one\n", total, search, shown)
				if total == 0 {
					fmt.Fprintln(stderr, "# the guide says nothing about it; 'altscore workflows-v2 schema-guide' lists every section")
				}
				return output.JSON(matches)
			}
			if len(args) == 2 && args[0] == "tasks" {
				if t, changed := resolveTaskTypeName(args[1], validTaskTypes); changed {
					fmt.Fprintf(stderr, "# task type %q read as %q\n", args[1], t)
					args = []string{args[0], t}
				}
			}
			data, _, err := c.Do("GET", "borrower_central", wfv2SchemaGuidePath(args, full), nil)
			if err != nil {
				return err
			}
			if len(args) == 1 && args[0] == "tasks" && !full {
				if index, err := compactTaskTypeIndex(data); err == nil {
					fmt.Fprintf(stderr, "# %d task types; notes=false means introspected fields only, no hand-written notes. 'schema-guide tasks <type>' prints one; --full prints the raw section\n", len(index.Types))
					return output.JSON(index)
				}
			}
			return output.RawJSON(data)
		},
	}
	cmd.Flags().BoolVar(&full, "full", false, "Print the whole guide (~50k tokens) instead of the index; with 'tasks', the raw tasks section")
	cmd.Flags().StringVar(&search, "search", "", "find a word anywhere in the guide: path, the command that opens it, and a snippet")
	return cmd
}
