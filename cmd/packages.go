package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// makePkContentCmd fetches a package's stored payload. `packages get` returns
// the envelope only (alias, source, tags, contentType); the extracted data a
// workflow author wants to see lives one path segment further, and until now
// the only way to read it was the raw `api GET` escape hatch.
func makePkContentCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "content <package-id>",
		Short: "Get the stored content of a package",
		Long: `Retrieve the content (the extracted or enriched payload) of one package.

'packages get' returns the envelope: alias, borrowerId, sourceId, tags,
contentType. This command returns what the package holds, which is what a
package-io node reads at run time, so it is the fastest way to check field
names and real values before authoring a rule or a custom variable.`,
		Example: `  altscore packages content <package-id>
  altscore packages content <package-id> | jq 'keys'
  altscore packages list --filter borrower-id=<id> | jq -r '.[] | "\(.id)\t\(.alias)"'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v1/stores/packages/%s/content", args[0])
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

// makePkAttachmentsCmd lists a package's files with a signed download link each:
// the same list a package-io read with includeAttachments hands a flow, and the
// way to check what a package-io write with attachments stored.
func makePkAttachmentsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "attachments <package-id>",
		Short: "List the files attached to a package, with download links",
		Long: `List the attachments of one package: attachmentId, label, fileExtension,
metadata, createdAt and url (a signed download link generated on each call).

'packages get' only says whether there are any (hasAttachments). Inside a
workflow, a package-io read with packageConfig.includeAttachments returns the
same files; a package-io write with packageConfig.attachments stores them.`,
		Example: `  altscore packages attachments <package-id>
  altscore packages attachments <package-id> | jq -r '.[] | "\(.label)\t\(.url)"'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/v1/stores/packages/%s/attachments", args[0])
			data, _, err := c.Do("GET", "borrower_central", path, nil)
			if err != nil {
				return err
			}
			return output.RawJSON(data)
		},
	}
}

const (
	pkSignedUploadPath = "/v1/stores/packages/commands/attachments/generate-upload-signed-url"
	pkSignedCommitPath = "/v1/stores/packages/commands/attachments/commit-signed-url-upload"
	// The direct per-package upload goes through BC itself, which takes at most this.
	pkDirectUploadMaxBytes = 32 * 1024 * 1024
)

type pkUploadResult struct {
	PackageID    string            `json:"packageId"`
	AttachmentID string            `json:"attachmentId,omitempty"`
	FileName     string            `json:"fileName,omitempty"`
	Label        string            `json:"label"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	ContentType  string            `json:"contentType,omitempty"`
	SizeBytes    int64             `json:"sizeBytes"`
	Via          string            `json:"via"`
}

// uploadPackageAttachment attaches one local file to a package. The bytes go straight
// to storage through a signed URL, so there is no size limit; BC signs only the
// extensions it knows and answers 400 for the rest, which keep the direct multipart
// upload (the same one the Hub uses for them).
func uploadPackageAttachment(c *client.Client, packageID, filePath, label string, metadata map[string]string, stderr io.Writer) (*pkUploadResult, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", filePath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory, not a file", filePath)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("%s is empty", filePath)
	}
	name := filepath.Base(filePath)
	res := &pkUploadResult{PackageID: packageID, Label: label, Metadata: metadata, SizeBytes: info.Size()}

	data, status, err := c.Do("POST", "borrower_central", pkSignedUploadPath, map[string]string{"fileName": name})
	if status == http.StatusBadRequest {
		return uploadPackageAttachmentDirect(c, res, filePath, name, stderr)
	}
	if err != nil {
		return nil, err
	}
	var signed struct {
		SignedURL    string `json:"signedUrl"`
		AttachmentID string `json:"attachmentId"`
		FileName     string `json:"fileName"`
		ContentType  string `json:"contentType"`
	}
	if err := json.Unmarshal(data, &signed); err != nil || signed.SignedURL == "" {
		return nil, fmt.Errorf("could not parse the signed upload response")
	}

	fmt.Fprintf(stderr, "# uploading %s (%.1f MB)\n", name, float64(info.Size())/(1024*1024))
	sent, err := c.PutSignedURL(signed.SignedURL, filePath, signed.ContentType)
	if err != nil {
		return nil, err
	}
	res.SizeBytes = sent

	commit := map[string]any{"packageId": packageID, "attachmentFileName": signed.FileName, "label": label}
	if metadata != nil {
		commit["metadata"] = metadata
	}
	if _, _, err := c.Do("POST", "borrower_central", pkSignedCommitPath, commit); err != nil {
		return nil, fmt.Errorf("the file is in storage but attaching it to the package failed: %w", err)
	}
	res.AttachmentID = signed.AttachmentID
	res.FileName = signed.FileName
	res.ContentType = signed.ContentType
	res.Via = "signed-url"
	return res, nil
}

func uploadPackageAttachmentDirect(c *client.Client, res *pkUploadResult, filePath, name string, stderr io.Writer) (*pkUploadResult, error) {
	if res.Metadata != nil {
		return nil, fmt.Errorf("%s: --metadata is only stored for the file types the signed upload accepts "+
			"(pdf, xlsx, xls, csv, json, zip, docx, txt, images, mp4, ...)", name)
	}
	if res.SizeBytes > pkDirectUploadMaxBytes {
		return nil, fmt.Errorf("%s is %.1f MB: this file type only uploads through the direct route, which takes at most 32 MB",
			name, float64(res.SizeBytes)/(1024*1024))
	}
	fmt.Fprintf(stderr, "# %s: file type not accepted by the signed upload, using the direct upload\n", name)
	newBody, contentType := multipartFileBodySized(filePath, "file", name, [][2]string{{"label", res.Label}}, res.SizeBytes)
	path := fmt.Sprintf("/v1/stores/packages/%s/attachments/upload", res.PackageID)
	if _, _, err := c.DoRaw("POST", "borrower_central", path, newBody, contentType); err != nil {
		return nil, err
	}
	res.Via = "direct"
	return res, nil
}

func makePkUploadCmd() *cobra.Command {
	var label, metadataJSON string
	cmd := &cobra.Command{
		Use:   "upload <package-id> <path>",
		Short: "Attach a local file to a package",
		Long: `Attach one local file to an existing package, as the Hub's package panel does.

The file goes straight to storage through a signed URL, so there is no size limit,
and is then registered on the package. File types the signed upload does not accept
fall back to the direct upload (32 MB at most).

--label defaults to the file name without its extension. --metadata takes a JSON
object of string values.

Prints {packageId, attachmentId, fileName, label, metadata, contentType, sizeBytes,
via}. Needs the bc.attachments.upload permission (bc.private.write for the direct
fallback).`,
		Example: `  altscore packages upload <package-id> ./clientes.xlsx
  altscore packages upload <package-id> ./reporte.pdf --label "Reporte junio" --metadata '{"kind":"report"}'
  altscore packages attachments <package-id>`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			metadata, err := parsePkMetadata(metadataJSON)
			if err != nil {
				return err
			}
			if label == "" {
				base := filepath.Base(args[1])
				label = strings.TrimSuffix(base, filepath.Ext(base))
			}
			c, err := loadClient()
			if err != nil {
				return err
			}
			res, err := uploadPackageAttachment(c, args[0], args[1], label, metadata, os.Stderr)
			if err != nil {
				return err
			}
			return output.JSON(res)
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "attachment label (default: file name without extension)")
	cmd.Flags().StringVar(&metadataJSON, "metadata", "", "JSON object of string metadata, e.g. '{\"kind\":\"report\"}'")
	return cmd
}

// parsePkMetadata reads --metadata: a JSON object whose values are all strings. A null
// object or a null/non-string value is refused rather than silently stored as "".
func parsePkMetadata(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded == nil {
		return nil, fmt.Errorf("--metadata must be a JSON object of string values, e.g. '{\"kind\":\"report\"}'")
	}
	metadata := make(map[string]string, len(decoded))
	for k, v := range decoded {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("--metadata %q must be a string, got %v", k, v)
		}
		metadata[k] = s
	}
	return metadata, nil
}
