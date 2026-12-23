package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
	"github.com/spf13/cobra"
)

// The files a multipart body declares on its own parts (a file part, anything inside a
// list) have no document key, so a test names them by the position of the part, under
// BC's reserved "$multipart" key of testDocuments / X-Test-Documents:
//
//	{"$multipart": {"files": {"<path>": {objectName, fileName}}, "lists": {"<path>": [<item>, ...]}}}
//
// A path follows the authored tree: "2" is the third part, "2.0" the first child of its
// object, "2[1].0" the first key of the second element of its list, "2[1].value" an element
// that is one plain value. "lists" gives a list its elements for the test (what {{item...}}
// reads); the files of those elements come only from "files". The same contract the Hub's
// "Archivos de prueba" block sends (app/model/workflows_v2/http_test_documents.py).

const (
	testMultipartKey   = "$multipart"
	maxTestPartFiles   = 50
	maxTestListElement = 10
)

// The path grammar BC accepts (_PART_PATH_RE).
var testPartPathRegex = regexp.MustCompile(`^\d+(?:\[\d+\])?(?:\.(?:\d+|value)(?:\[\d+\])?)*$`)

// testFileFlags are every flag that puts a local file or a test element in place of what
// a source or an http node would send, for ONE test.
type testFileFlags struct {
	files     []string // --test-file <document>=<path>
	partFiles []string // --test-part-file <part path>=<path>
	lists     []string // --test-list <part path>=<json array | @file.json>
}

func (f testFileFlags) empty() bool {
	return len(f.files) == 0 && len(f.partFiles) == 0 && len(f.lists) == 0
}

// localPaths is every file the flags will upload, for readBodyOrEmpty's "no body needed" check.
func (f testFileFlags) localPaths() []string {
	return append(append([]string{}, f.files...), f.partFiles...)
}

func bindTestFileFlags(cmd *cobra.Command, f *testFileFlags, files string) {
	cmd.Flags().StringArrayVar(&f.files, "test-file", nil, files)
	cmd.Flags().StringArrayVar(&f.partFiles, "test-part-file", nil, "<part path>=<path>: send a local file as the file of that multipart part, in this test only, e.g. 0 or 2[0].1 (repeatable)")
	cmd.Flags().StringArrayVar(&f.lists, "test-list", nil, "<part path>=<json array | @file.json>: the elements of that multipart list in this test, what {{item...}} reads (repeatable)")
}

type checkedTestMultipart struct {
	pathOrder []string
	filePaths map[string]string
	lists     map[string][]any
}

func parseTestPartPath(flag, spec string) (string, string, error) {
	path, value, ok := strings.Cut(spec, "=")
	path = strings.TrimSpace(path)
	if !ok || path == "" || strings.TrimSpace(value) == "" {
		return "", "", fmt.Errorf("%s %q: use <part path>=<value>, e.g. %s 0=... or %s 2[0].1=...", flag, spec, flag, flag)
	}
	if !testPartPathRegex.MatchString(path) {
		return "", "", fmt.Errorf("%s %q: %q is not a part path: the part's position (0 is the first part), .N for a child of an object, [N] for an element of a list, .value for an element that is one plain value (e.g. 2[0].1)", flag, spec, path)
	}
	return path, value, nil
}

// checkTestMultipart validates --test-part-file and --test-list without uploading
// anything: the spec, the path grammar, BC's limits, readable files and well-formed lists.
func checkTestMultipart(partFiles, lists []string) (*checkedTestMultipart, error) {
	out := &checkedTestMultipart{filePaths: map[string]string{}, lists: map[string][]any{}}
	for _, spec := range partFiles {
		path, file, err := parseTestPartPath("--test-part-file", spec)
		if err != nil {
			return nil, err
		}
		if _, dup := out.filePaths[path]; dup {
			return nil, fmt.Errorf("--test-part-file gives part %s twice: one file per part path", path)
		}
		if _, err := checkUploadableFile(file); err != nil {
			return nil, fmt.Errorf("--test-part-file %s: %w", path, err)
		}
		fh, err := os.Open(file)
		if err != nil {
			return nil, fmt.Errorf("--test-part-file %s: cannot read %s: %w", path, file, err)
		}
		fh.Close()
		out.pathOrder = append(out.pathOrder, path)
		out.filePaths[path] = file
	}
	if len(out.filePaths) > maxTestPartFiles {
		return nil, fmt.Errorf("--test-part-file gives %d files: at most %d in one test", len(out.filePaths), maxTestPartFiles)
	}
	for _, spec := range lists {
		path, value, err := parseTestPartPath("--test-list", spec)
		if err != nil {
			return nil, err
		}
		if _, dup := out.lists[path]; dup {
			return nil, fmt.Errorf("--test-list gives list %s twice", path)
		}
		raw := []byte(strings.TrimSpace(value))
		if strings.HasPrefix(value, "@") {
			if raw, err = os.ReadFile(strings.TrimPrefix(value, "@")); err != nil {
				return nil, fmt.Errorf("--test-list %s: %w", path, err)
			}
		}
		var items []any
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, fmt.Errorf("--test-list %s: the elements must be a JSON array (e.g. '[{\"tipo\":\"ine\"}]'): %w", path, err)
		}
		if len(items) > maxTestListElement {
			return nil, fmt.Errorf("--test-list %s gives %d elements: at most %d per list", path, len(items), maxTestListElement)
		}
		out.lists[path] = items
	}
	return out, nil
}

// check validates every test flag; callers run it before ANY upload (--input-file
// included), so a mistake leaves nothing uploaded.
func (f testFileFlags) check() error {
	if _, _, err := checkTestFiles(f.files); err != nil {
		return err
	}
	_, err := checkTestMultipart(f.partFiles, f.lists)
	return err
}

// build uploads the files and returns the testDocuments object, nil when there is none.
// Everything is checked before the first upload.
func (f testFileFlags) build(c *client.Client, stderr io.Writer) (map[string]any, error) {
	if f.empty() {
		return nil, nil
	}
	if err := f.check(); err != nil {
		return nil, err
	}
	mp, _ := checkTestMultipart(f.partFiles, f.lists)
	docs, err := uploadTestDocuments(c, f.files, stderr)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for key, files := range docs {
		out[key] = files
	}
	if len(mp.filePaths) == 0 && len(mp.lists) == 0 {
		return out, nil
	}
	files := map[string]testDocumentFile{}
	for _, path := range mp.pathOrder {
		up, err := uploadFileRef(c, mp.filePaths[path])
		if err != nil {
			return nil, fmt.Errorf("--test-part-file %s: %w", path, err)
		}
		files[path] = testDocumentFile{ObjectName: up.FileRef, FileName: up.FileName}
		fmt.Fprintf(stderr, "# uploaded %s -> %s (test part %s)\n", mp.filePaths[path], up.FileRef, path)
	}
	section := map[string]any{}
	if len(files) > 0 {
		section["files"] = files
	}
	if len(mp.lists) > 0 {
		section["lists"] = mp.lists
	}
	out[testMultipartKey] = section
	return out, nil
}
