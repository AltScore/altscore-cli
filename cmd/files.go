package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/AltScore/altscore-cli/internal/output"
	"github.com/spf13/cobra"
)

// A workflow input declared {type: "string", format: "file-ref"} takes the fileName the
// attachments upload returns (attachments/<tenant>/<uuid>.<ext>), never a URL. These
// helpers do that upload so a CLI user passes a local path, exactly as the Hub's run
// form does with its file picker.

const (
	fileRefUploadPath = "/v1/stores/packages/commands/attachments/upload"
	fileRefPrefix     = "attachments/"
	// The upload route refuses above this; the reading nodes cap at 20 MB and say so.
	fileRefUploadMaxBytes = 32 * 1024 * 1024
)

type fileRefUpload struct {
	FileRef     string `json:"fileRef"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType,omitempty"`
	SizeBytes   int64  `json:"sizeBytes"`
}

func checkUploadableFile(filePath string) (int64, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return 0, fmt.Errorf("cannot read %s: %w", filePath, err)
	}
	if info.IsDir() {
		return 0, fmt.Errorf("%s is a directory, not a file", filePath)
	}
	if info.Size() == 0 {
		return 0, fmt.Errorf("%s is empty", filePath)
	}
	if info.Size() > fileRefUploadMaxBytes {
		return 0, fmt.Errorf("%s is %.1f MB: the upload takes at most 32 MB (the reading nodes, 20 MB)",
			filePath, float64(info.Size())/(1024*1024))
	}
	if filepath.Ext(filePath) == "" {
		return 0, fmt.Errorf("%s has no extension: the upload needs one (.xlsx, .csv, .pdf, .png, .jpg, ...)", filePath)
	}
	return info.Size(), nil
}

// uploadFileRef uploads one local file and returns the reference a file-ref input takes.
func uploadFileRef(c *client.Client, filePath string) (*fileRefUpload, error) {
	size, err := checkUploadableFile(filePath)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(filePath)
	// No attachmentFileName: BC names the object under the caller's tenant folder,
	// the only place a workflow reads a file-ref from.
	newBody, contentType := multipartFileBody(filePath, "file", name)
	data, _, err := c.DoRaw("POST", "borrower_central", fileRefUploadPath, newBody, contentType)
	if err != nil {
		return nil, err
	}
	var res struct {
		FileName    string `json:"fileName"`
		ContentType string `json:"contentType"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("could not parse the upload response: %w", err)
	}
	if !strings.HasPrefix(res.FileName, fileRefPrefix) {
		return nil, fmt.Errorf("the upload answered fileName %q, not an %s<tenant>/... object: a workflow "+
			"would refuse it as a file input", res.FileName, fileRefPrefix)
	}
	return &fileRefUpload{FileRef: res.FileName, FileName: name, ContentType: res.ContentType, SizeBytes: size}, nil
}

// parseInputFileSpecs reads repeated --input-file <input>=<path> flags. The path may
// itself contain '=', so only the first one separates.
func parseInputFileSpecs(specs []string) ([][2]string, error) {
	parsed := make([][2]string, 0, len(specs))
	seen := map[string]bool{}
	for _, spec := range specs {
		key, path, ok := strings.Cut(spec, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.TrimSpace(path) == "" {
			return nil, fmt.Errorf("--input-file %q: use <input>=<path>, e.g. --input-file matriz=./matriz.xlsx", spec)
		}
		if seen[key] {
			return nil, fmt.Errorf("--input-file names the input %q twice", key)
		}
		seen[key] = true
		parsed = append(parsed, [2]string{key, path})
	}
	return parsed, nil
}

// withInputFiles uploads each --input-file and sets its reference on the JSON body.
// An input the body already sets is refused rather than silently replaced.
func withInputFiles(c *client.Client, body json.RawMessage, specs []string, stderr io.Writer) (json.RawMessage, error) {
	if len(specs) == 0 {
		return body, nil
	}
	parsed, err := parseInputFileSpecs(specs)
	if err != nil {
		return nil, err
	}
	// json.RawMessage values keep every other input byte for byte: decoding into any
	// would turn numbers into float64 and lose precision on large ids.
	inputs := map[string]json.RawMessage{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &inputs); err != nil || inputs == nil {
			return nil, fmt.Errorf("--input-file needs the body to be a JSON object of inputs")
		}
	}
	for _, kv := range parsed {
		if _, exists := inputs[kv[0]]; exists {
			return nil, fmt.Errorf("the body already sets %q; drop it from the body or from --input-file", kv[0])
		}
	}
	for _, kv := range parsed {
		up, err := uploadFileRef(c, kv[1])
		if err != nil {
			return nil, fmt.Errorf("--input-file %s: %w", kv[0], err)
		}
		ref, err := json.Marshal(up.FileRef)
		if err != nil {
			return nil, err
		}
		inputs[kv[0]] = ref
		fmt.Fprintf(stderr, "# uploaded %s -> %s (input %s)\n", kv[1], up.FileRef, kv[0])
	}
	return json.Marshal(inputs)
}

// readBodyOrEmpty is readBody for the commands that take --input-file. With files and
// no --body the body is {} and stdin is NOT read: a script or CI step often has a stdin
// pipe that never closes, and waiting on it hangs the command. To pipe a body together
// with files, pass --body - explicitly.
func readBodyOrEmpty(bodyFlag string, inputFiles []string) (json.RawMessage, error) {
	if bodyFlag == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, fmt.Errorf("cannot read stdin: %w", err)
		}
		var raw json.RawMessage
		if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &raw); err != nil {
			return nil, fmt.Errorf("invalid JSON from stdin: %w", err)
		}
		return raw, nil
	}
	if bodyFlag == "" && len(inputFiles) > 0 {
		return json.RawMessage(`{}`), nil
	}
	return readBody(bodyFlag)
}

func makeFilesGroupCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "files",
		Short: "Upload files that workflows receive as inputs (file-ref)",
		Long: `A v2 workflow input declared {"type": "string", "format": "file-ref"} receives a FILE:
its value is the reference the attachments upload returns (attachments/<tenant>/...),
which never expires, unlike a signed URL. Map it into any node field that takes a
file: document-extraction documentUrl, spreadsheet-extraction fileUrl,
spreadsheet-builder template fileFrom, package-io write attachments, contact and
End emailReport attachments, End attachments (type url), http documents[].url and
multipart file.url, sftp upload attachmentId. Nodes read it from storage, and only
from the run's own tenant (another tenant's file is FILE_REF_NOT_FOUND).

  upload   upload local files; prints one {fileRef, fileName, contentType, sizeBytes} each

To upload and run in one step, use --input-file on 'workflows-v2 execute',
'execute-by-alias' and 'tasks-v2 preview'.`,
	}
	group.AddCommand(makeFilesUploadCmd())
	return group
}

func makeFilesUploadCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "upload <path> [path...]",
		Short: "Upload files and print the reference a file-ref input takes",
		Long: `Upload one or more local files to the tenant's private attachments folder.
Prints a JSON array with one {fileRef, fileName, contentType, sizeBytes} per file;
put fileRef in a file-ref input (an execute body, a batch row).`,
		Example: `  altscore files upload ./matriz.xlsx
  altscore files upload ./cedula-frente.png ./cedula-reverso.png`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			results := make([]*fileRefUpload, 0, len(args))
			for _, path := range args {
				up, err := uploadFileRef(c, path)
				if err != nil {
					return err
				}
				results = append(results, up)
			}
			return output.JSON(results)
		},
	}
}
