package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// attachment-slots: the files an End node can put inside its PDF report or hand over
// apart (pdfConfig.mergeAttachments). The Hub's "Adjuntos del flujo" panel reads the
// same endpoint; Borrower Central owns the rules, the CLI only shows them.

type attachmentSlotOrigin struct {
	NodeAlias string `json:"nodeAlias,omitempty"`
	Path      string `json:"path,omitempty"`
}

type attachmentSlot struct {
	Ref         string               `json:"ref"`
	Kind        string               `json:"kind"`
	Label       string               `json:"label"`
	FileType    string               `json:"fileType"`
	Insertable  string               `json:"insertable"`
	Cardinality string               `json:"cardinality"`
	Origin      attachmentSlotOrigin `json:"origin"`
}

// The End node the slots are for: --end when given (it must be an end node of this
// graph), else the graph's only end node.
func pickEndNodeID(wf map[string]any, requested string) (string, error) {
	var ends []string
	for _, n := range asSlice(wf["nodes"]) {
		nm := asMap(n)
		if t, _ := nm["type"].(string); t != "end" {
			continue
		}
		if id, _ := nm["nodeId"].(string); id != "" {
			ends = append(ends, id)
		}
	}
	sort.Strings(ends)
	if requested != "" {
		for _, id := range ends {
			if id == requested {
				return id, nil
			}
		}
		if len(ends) == 0 {
			return "", fmt.Errorf("--end %q: this workflow version has no end node", requested)
		}
		return "", fmt.Errorf("--end %q is not an end node of this workflow version; its end nodes: %s", requested, strings.Join(ends, ", "))
	}
	switch len(ends) {
	case 0:
		return "", fmt.Errorf("this workflow version has no end node, so nothing can carry a PDF report")
	case 1:
		return ends[0], nil
	default:
		return "", fmt.Errorf("this workflow version has %d end nodes (%s): pick one with --end <nodeId>", len(ends), strings.Join(ends, ", "))
	}
}

// POST /v2/workflows/attachment-slots with the body /v2/workflows/validate takes (the
// saved workflow; task bodies are resolved server-side) plus endNodeId.
func fetchAttachmentSlots(c clientDoer, wf map[string]any, endNodeID string) (json.RawMessage, []attachmentSlot, error) {
	body := map[string]any{"workflow": wf, "endNodeId": endNodeID}
	data, status, err := c.Do("POST", "borrower_central", "/v2/workflows/attachment-slots", body)
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return nil, nil, fmt.Errorf("POST /v2/workflows/attachment-slots is not served by this Borrower Central " +
			"(\"Unificar todo en un solo PDF\" is not deployed there yet)")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("attachment slots: %w", err)
	}
	var res struct {
		Slots *[]attachmentSlot `json:"slots"`
	}
	if err := json.Unmarshal(data, &res); err != nil || res.Slots == nil {
		return nil, nil, fmt.Errorf("unexpected response from POST /v2/workflows/attachment-slots (no 'slots' list)")
	}
	return data, *res.Slots, nil
}

func renderAttachmentSlots(w io.Writer, slots []attachmentSlot) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "REF\tKIND\tLABEL\tTYPE\tINSERTABLE\tCARDINALITY")
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	for _, s := range slots {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			dash(s.Ref), dash(s.Kind), dash(s.Label), dash(s.FileType), dash(s.Insertable), dash(s.Cardinality))
	}
	return tw.Flush()
}

func makeWfv2AttachmentSlotsCmd() *cobra.Command {
	var endNodeID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "attachment-slots <alias-or-id> [version]",
		Short: "List the files an End node can merge into its PDF report or deliver apart",
		Long: `POST /v2/workflows/attachment-slots: every attachment slot of one End node -- the
files a run of this version can produce for it, each needing a decision when
pdfConfig.mergeAttachments is on: "inside" (an attachment / subflowAttachments
section in pdfConfig.sourcesConfig) or "apart" (an entry in pdfConfig.separate).
The Hub's report editor reads the same list.

Only nodes upstream of the End node count. Columns:
  REF          what a section or separate[] entry names: the End attachment's
               id, node:<alias> (a source report or a spreadsheet), or subflows
  KIND         endAttachment | sourceReport | spreadsheet | subflows
  TYPE         pdf | image | other | unknown (decided at run time)
  INSERTABLE   yes | no (deliver it apart) | unknown
  CARDINALITY  one | optional (may not come) | many (subflows: known at run time)

Which version:
  <id>                  that exact version
  <alias>               the ACTIVE version
  <alias-or-id> <n>     version n ("latest" is the highest, the open DRAFT included)

--end <nodeId> picks the End node; without it the version's only End node is used.
Prints a table; --json prints the server's response ({slots: [...]}, with origin).
Set the decisions in the spec ('workflows-v2 apply --help', "PDF attachments").`,
		Example: `  altscore workflows-v2 attachment-slots validaciones-proveedores
  altscore workflows-v2 attachment-slots validaciones-proveedores latest --end end
  altscore workflows-v2 attachment-slots <workflow-id> --json | jq -r '.slots[] | select(.insertable == "no") | .ref'`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			version := ""
			if len(args) == 2 {
				version = args[1]
			}
			wf, err := loadWorkflowVersionForPins(c, args[0], version)
			if err != nil {
				return err
			}
			return runAttachmentSlots(c, cmd.OutOrStdout(), cmd.ErrOrStderr(), wf, endNodeID, asJSON)
		},
	}
	cmd.Flags().StringVar(&endNodeID, "end", "", "the End node's nodeId (default: the version's only End node)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the server's response as JSON instead of a table")
	return cmd
}

func runAttachmentSlots(c clientDoer, out, errOut io.Writer, wf map[string]any, endNodeID string, asJSON bool) error {
	endID, err := pickEndNodeID(wf, endNodeID)
	if err != nil {
		return err
	}
	raw, slots, err := fetchAttachmentSlots(c, wf, endID)
	if err != nil {
		return err
	}
	if asJSON {
		// Re-indented like every JSON this CLI prints, unknown keys kept.
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("attachment slots: %w", err)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(v)
	}
	if len(slots) == 0 {
		fmt.Fprintf(errOut, "# end node %q has no attachment slots: its report has nothing to merge\n", endID)
		return nil
	}
	return renderAttachmentSlots(out, slots)
}
