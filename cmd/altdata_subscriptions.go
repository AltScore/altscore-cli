package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// enabledSourcesPath is the tenant's enabled AltScore sources ("Suscripciones" in the
// Hub), the one list the Hub, this CLI and workflow authoring read (HQ-2340).
const enabledSourcesPath = "/v1/application/hub-settings/enabled-altdata-sources"

func makeAltdataSubscriptionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "subscriptions",
		Short: "The AltScore sources this tenant has enabled",
		Long: `List, enable and disable the tenant's AltScore sources (the Hub's "Suscripciones").

A workflow node may only ADD a source the tenant has enabled: creating or versioning
a task (including 'workflows-v2 apply') that adds one that is not enabled is refused
with SOURCES_NOT_ENABLED. A source a task already had stays allowed, and running a
workflow never checks this list.

Enabling and disabling require the workflows_admin role. Without it, ask an
administrator of the tenant, or request access from the Hub.`,
	}
	cmd.AddCommand(makeAltdataSubscriptionsListCmd())
	cmd.AddCommand(makeAltdataSubscriptionsSetCmd("enable", "POST", "Enable an AltScore source for this tenant"))
	cmd.AddCommand(makeAltdataSubscriptionsSetCmd("disable", "DELETE", "Disable an AltScore source for this tenant"))
	return cmd
}

func makeAltdataSubscriptionsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List the enabled source ids",
		Example: `  altscore altdata subscriptions list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			data, _, err := c.Do("GET", "borrower_central", enabledSourcesPath, nil)
			if err != nil {
				return err
			}
			var body struct {
				SourceIDs []string `json:"sourceIds"`
			}
			if err := json.Unmarshal(data, &body); err != nil {
				return fmt.Errorf("decoding enabled sources: %w", err)
			}
			if body.SourceIDs == nil {
				body.SourceIDs = []string{}
			}
			return output.JSON(body.SourceIDs)
		},
	}
}

func makeAltdataSubscriptionsSetCmd(use, method, short string) *cobra.Command {
	return &cobra.Command{
		Use:     use + " <source-id>",
		Short:   short,
		Example: fmt.Sprintf("  altscore altdata subscriptions %s ECU-PUB-0001", use),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := enabledSourcesPath + "/" + url.PathEscape(args[0])
			if _, _, err := c.Do(method, "borrower_central", path, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%sd %s\n", use, args[0])
			return nil
		},
	}
}
