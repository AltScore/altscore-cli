package cmd

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
)

const (
	minutesPerDay       = 24 * 60
	minRetentionMinutes = 60
	maxRetentionMinutes = 3650 * minutesPerDay
)

func attachmentsRetentionPath(alias string) string {
	return fmt.Sprintf("/v2/workflows/%s/attachments-retention", alias)
}

// parseRetention reads a duration as the person would type it: a bare number is
// days (the common case), or a number with a unit: m (minutes), h (hours), d (days).
// It returns minutes, validated against the same bounds the server enforces, so a
// typo never reaches a policy that deletes files.
func parseRetention(raw string) (int, error) {
	text := strings.ToLower(strings.TrimSpace(raw))
	unit := minutesPerDay
	switch {
	case strings.HasSuffix(text, "m"):
		unit, text = 1, strings.TrimSuffix(text, "m")
	case strings.HasSuffix(text, "h"):
		unit, text = 60, strings.TrimSuffix(text, "h")
	case strings.HasSuffix(text, "d"):
		text = strings.TrimSuffix(text, "d")
	}
	n, err := strconv.Atoi(text)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("retention must be a whole number of days, or with a unit like 90m, 12h, 30d; got %q", raw)
	}
	if n > maxRetentionMinutes/unit {
		return 0, fmt.Errorf("retention must be at most 3650 days; got %q", raw)
	}
	minutes := n * unit
	if minutes < minRetentionMinutes {
		return 0, fmt.Errorf("retention must be at least 60 minutes (1h); got %q", raw)
	}
	return minutes, nil
}

// batchWarning is the note printed after a retention under one day: each batch row's
// deadline counts from that row, but post-processing runs when the whole batch ends.
func batchWarning(minutes int) string {
	if minutes >= minutesPerDay {
		return ""
	}
	return "Note: under 1 day, a batch that takes longer than this will run its post-processing\n" +
		"after the files of its first rows were already deleted.\n"
}

func retentionBody(raw string) (json.RawMessage, error) {
	minutes, err := parseRetention(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]int{"retentionMinutes": minutes})
}

func doAttachmentsRetention(c *client.Client, method, alias string, body json.RawMessage) (json.RawMessage, error) {
	data, _, err := c.Do(method, "borrower_central", attachmentsRetentionPath(alias), body)
	return data, err
}

func makeWfv2AttachmentsRetentionGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "attachments-retention",
		Short: "How long the files of a v2 workflow's runs are kept",
		Long: `A per-workflow (alias-level, every version) retention for the FILES of its runs.

With a policy, an hourly pass deletes the stored files of this workflow's execution
outputs (single runs and batch rows) once that time has passed since each run
finished (up to an hour later). The policy is stored in minutes (retentionMinutes),
from 60 minutes to 3650 days.
Each attachment record is kept and marked expiredAt; only the file is gone, and
it cannot be recovered. A batch's post-processing run follows the policy of the
post-processing workflow, not the batch's. Legacy workflows, batch input files and
exports are never touched.

No policy (the default) = files are kept forever. 'delete' goes back to that.

Expired files are left out of 'executions get-output-attachments' and
'get-subflow-attachments' unless --include-expired.`,
	}
	group.AddCommand(makeWfv2AttachmentsRetentionGetCmd())
	group.AddCommand(makeWfv2AttachmentsRetentionSetCmd())
	group.AddCommand(makeWfv2AttachmentsRetentionDeleteCmd())
	return group
}

func makeWfv2AttachmentsRetentionGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <alias-or-id>",
		Short: "Show the retention of a v2 workflow (retentionMinutes null = kept forever)",
		Long: `Returns {workflowAlias, retentionMinutes, isDefault, updatedAt, updatedBy}.
retentionMinutes null and isDefault true mean the files are kept forever.`,
		Example: `  altscore workflows-v2 attachments-retention get my-wf`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			data, err := doAttachmentsRetention(c, "GET", alias, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2AttachmentsRetentionSetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "set <alias-or-id> <duration>",
		Short: "Delete the files of a v2 workflow's runs some time after each run finished",
		Long: `Set the retention. <duration> is a number of days (90), or a number with a
unit: 90m (minutes), 12h (hours), 30d (days). From 60 minutes to 3650 days.

From the next hourly pass, the files of every run of this workflow that finished
longer ago than that are DELETED (the attachment records stay, marked expiredAt).
Files already deleted cannot be recovered by raising or removing the policy later.`,
		Example: `  altscore workflows-v2 attachments-retention set my-wf 90     # 90 days
  altscore workflows-v2 attachments-retention set my-wf 12h
  altscore workflows-v2 attachments-retention set my-wf 90m`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			minutes, err := parseRetention(args[1])
			if err != nil {
				return err
			}
			body, err := retentionBody(args[1])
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
			data, err := doAttachmentsRetention(c, "PUT", alias, body)
			if err != nil {
				return err
			}
			if note := batchWarning(minutes); note != "" {
				fmt.Fprint(cmd.ErrOrStderr(), note)
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2AttachmentsRetentionDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <alias-or-id>",
		Short: "Remove the retention: keep this workflow's files forever (the default)",
		Long: `Remove the policy. From now on no file of this workflow is deleted. Files a
previous pass already deleted stay deleted (their records stay marked expiredAt).`,
		Example: `  altscore workflows-v2 attachments-retention delete my-wf`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			alias, err := resolveWorkflowAlias(c, args[0])
			if err != nil {
				return err
			}
			data, err := doAttachmentsRetention(c, "DELETE", alias, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}
