package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/AltScore/altscore-cli/internal/output"
)

// buildLegacyRedirectBody is the PATCH /v2/workflows/{alias}/legacy-redirect body.
// legacyVersion is sent only when set: without it Borrower Central writes the
// pointer to every version of the legacy alias.
func buildLegacyRedirectBody(legacyAlias, legacyVersion, enabled string) (json.RawMessage, error) {
	if legacyAlias == "" {
		return nil, fmt.Errorf("--legacy-alias is required")
	}
	if enabled == "" {
		return nil, fmt.Errorf("--enabled is required (true or false)")
	}
	on, err := strconv.ParseBool(enabled)
	if err != nil {
		return nil, fmt.Errorf("--enabled must be true or false, got %q", enabled)
	}
	body := map[string]any{"legacyAlias": legacyAlias, "enabled": on}
	if legacyVersion != "" {
		body["legacyVersion"] = legacyVersion
	}
	return json.Marshal(body)
}

func makeWfv2LegacyRedirectGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "legacy-redirect",
		Short: "Redirect legacy (v1) workflow executions to a v2 workflow",
		Long: `A legacy (v1) workflow can be redirected to a v2 alias: calls to
/v1/workflows/{alias}/{version}/execute then run the v2 alias' latest published
version instead of the legacy engine, so client integrations keep working unchanged.

The pointer is stored per legacy VERSION. Without --legacy-version it is written to
every version of the legacy alias; with it, only that version is redirected (for
example when v1 is called by one integration and v2 by another).`,
	}
	group.AddCommand(makeWfv2LegacyRedirectGetCmd())
	group.AddCommand(makeWfv2LegacyRedirectSetCmd())
	return group
}

func makeWfv2LegacyRedirectGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <v2-alias-or-id>",
		Short: "List the legacy workflows redirected to a v2 workflow, per version",
		Long: `Returns every legacy alias pointing at the v2 alias, with versionStates (one
entry per redirected legacy version, enabled or not), availableVersions (every
version of the legacy alias) and the target's readiness (published version,
standard output).`,
		Example: `  altscore workflows-v2 legacy-redirect get kyc-v3-onboarding`,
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
			path := fmt.Sprintf("/v2/workflows/%s/legacy-redirect", url.PathEscape(alias))
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

func makeWfv2LegacyRedirectSetCmd() *cobra.Command {
	var legacyAlias, legacyVersion, enabled string

	cmd := &cobra.Command{
		Use:   "set <v2-alias-or-id>",
		Short: "Redirect a legacy workflow (or one version of it) to a v2 workflow, or switch it off",
		Long: `Point a legacy (v1) workflow at the given v2 alias, or switch the pointer off.

  --legacy-alias    the legacy workflow alias (required)
  --legacy-version  only this legacy version (e.g. v1); omit for every version
  --enabled         true to redirect, false to switch off (required). Switching off
                    keeps the configured target visible; it is not a delete.

Enabling requires a published (ACTIVE) version of the v2 alias and is refused for a
legacy version that declares file inputs.`,
		Example: `  altscore workflows-v2 legacy-redirect set kyc-v3-onboarding --legacy-alias kyc --legacy-version v1 --enabled=true
  altscore workflows-v2 legacy-redirect set kyc-v3-onboarding --legacy-alias kyc --enabled=false`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := buildLegacyRedirectBody(legacyAlias, legacyVersion, enabled)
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
			path := fmt.Sprintf("/v2/workflows/%s/legacy-redirect", url.PathEscape(alias))
			data, _, err := c.Do("PATCH", "borrower_central", path, body)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}

	cmd.Flags().StringVar(&legacyAlias, "legacy-alias", "", "legacy (v1) workflow alias")
	cmd.Flags().StringVar(&legacyVersion, "legacy-version", "", "only this legacy version (omit = every version)")
	cmd.Flags().StringVar(&enabled, "enabled", "", "true|false")
	return cmd
}
