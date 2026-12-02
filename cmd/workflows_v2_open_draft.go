package cmd

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/spf13/cobra"
)

// Batch policy and schedules are stored per VERSION, and a draft is born with a copy of
// the ACTIVE's. Publishing promotes the draft's copy, so a change written to the ACTIVE
// while a draft is open is undone by the next publish. The Hub asks before such a save;
// here the writes say so on stderr, and --also-draft repeats the write on the draft.

type openDraft struct {
	ID      string
	Version any
}

const alsoDraftHelp = "when the target is the ACTIVE version and a draft is open, write the same change to the draft too " +
	"(otherwise publishing the draft brings back its own copy)"

func addAlsoDraftFlag(cmd *cobra.Command, target *bool) {
	cmd.Flags().BoolVar(target, "also-draft", false, alsoDraftHelp)
}

// The open draft of the version `id` when that version is the ACTIVE one, else nil.
func findOpenDraftOf(c *client.Client, id string) (*openDraft, error) {
	data, _, err := c.Do("GET", "borrower_central", fmt.Sprintf("/v2/workflows/%s", id), nil)
	if err != nil {
		return nil, err
	}
	var wf map[string]any
	if err := json.Unmarshal(data, &wf); err != nil {
		return nil, fmt.Errorf("parse workflow %s: %w", id, err)
	}
	if status, _ := wf["status"].(string); status != "ACTIVE" {
		return nil, nil
	}
	alias, _ := wf["alias"].(string)
	if alias == "" {
		alias, _ = wf["workflowAlias"].(string)
	}
	draft, err := queryLatestWorkflowByAliasStatus(c, alias, "DRAFT")
	if err != nil || draft == nil {
		return nil, err
	}
	draftID, _ := draft["id"].(string)
	if draftID == "" {
		draftID, _ = draft["workflowId"].(string)
	}
	if draftID == "" || draftID == id {
		return nil, nil
	}
	return &openDraft{ID: draftID, Version: draft["version"]}, nil
}

// Runs after a write to `id` succeeded. Never fails the command: the write is done, and a
// lookup or a second write that fails is reported on stderr.
func followUpOpenDraft(c *client.Client, id string, alsoDraft bool, errOut io.Writer, write func(draftID string) error) {
	draft, err := findOpenDraftOf(c, id)
	if err != nil {
		fmt.Fprintf(errOut, "# WARNING: could not check for an open draft: %v\n", err)
		return
	}
	if draft == nil {
		return
	}
	if !alsoDraft {
		fmt.Fprintf(errOut, "# WARNING: draft v%v (%s) is open with its own copy of this setting: publishing it will undo "+
			"this change. Re-run with --also-draft, or target the draft id.\n", draft.Version, draft.ID)
		return
	}
	if err := write(draft.ID); err != nil {
		fmt.Fprintf(errOut, "# WARNING: saved on the ACTIVE version, but draft v%v (%s) could not be updated: %v\n",
			draft.Version, draft.ID, err)
		return
	}
	fmt.Fprintf(errOut, "# also applied to draft v%v (%s)\n", draft.Version, draft.ID)
}
