package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/AltScore/altscore-cli/internal/client"
)

// Test files: a local file that replaces one of a source's or an http node's declared
// documents for ONE test, exactly what the Hub's "Archivos de prueba" block does.
// Each file goes through the private attachments upload (the same one --input-file
// uses), and BC receives {"<document>": [{"objectName", "fileName"}]}: as testDocuments
// in a source's test-request body, as the X-Test-Documents header in a single-node test.
// BC accepts only objects in the caller's attachments folder and only declared keys.

const (
	// BC's limits for one test (app/model/workflows_v2/http_test_documents.py).
	maxTestDocumentKeys     = 20
	maxTestFilesPerDocument = 10
)

type testDocumentFile struct {
	ObjectName string `json:"objectName"`
	FileName   string `json:"fileName"`
}

// parseTestFileSpecs reads repeated --test-file <document>=<path> flags. A document
// may repeat: a part that sends every file of it (allFiles) takes several. Order is
// kept, per document, as given.
func parseTestFileSpecs(specs []string) ([]string, map[string][]string, error) {
	order := []string{}
	byKey := map[string][]string{}
	for _, spec := range specs {
		key, path, ok := strings.Cut(spec, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.TrimSpace(path) == "" {
			return nil, nil, fmt.Errorf("--test-file %q: use <document>=<path>, e.g. --test-file cedula=./cedula.jpg", spec)
		}
		if _, seen := byKey[key]; !seen {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], path)
	}
	if len(order) > maxTestDocumentKeys {
		return nil, nil, fmt.Errorf("--test-file names %d documents: at most %d in one test", len(order), maxTestDocumentKeys)
	}
	for _, key := range order {
		if n := len(byKey[key]); n > maxTestFilesPerDocument {
			return nil, nil, fmt.Errorf("--test-file gives %d files for %q: at most %d per document", n, key, maxTestFilesPerDocument)
		}
	}
	return order, byKey, nil
}

// checkTestFiles validates every --test-file without uploading anything: the spec,
// BC's limits, and that each path is a file this process can read. Callers run it
// before ANY upload (--input-file included), so a mistake leaves nothing uploaded.
func checkTestFiles(specs []string) ([]string, map[string][]string, error) {
	order, byKey, err := parseTestFileSpecs(specs)
	if err != nil {
		return nil, nil, err
	}
	for _, key := range order {
		for _, path := range byKey[key] {
			if _, err := checkUploadableFile(path); err != nil {
				return nil, nil, fmt.Errorf("--test-file %s: %w", key, err)
			}
			f, err := os.Open(path)
			if err != nil {
				return nil, nil, fmt.Errorf("--test-file %s: cannot read %s: %w", key, path, err)
			}
			f.Close()
		}
	}
	return order, byKey, nil
}

// checkSingleNodeTestFiles is every test flag's check plus the rule BC enforces on the
// header: test files only go with --test-task-id.
func checkSingleNodeTestFiles(flags testFileFlags, testTaskID string) error {
	if flags.empty() {
		return nil
	}
	if strings.TrimSpace(testTaskID) == "" {
		return fmt.Errorf("--test-file, --test-part-file and --test-list only apply to a single-node test: pass --test-task-id <task id> too (tasks-v2 get <alias> shows it)")
	}
	return flags.check()
}

// uploadTestDocuments uploads every --test-file and returns the testDocuments object,
// or nil when there are none. Every path is checked before the first upload, so a
// typo in the last one does not leave the first ones uploaded for nothing.
func uploadTestDocuments(c *client.Client, specs []string, stderr io.Writer) (map[string][]testDocumentFile, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	order, byKey, err := checkTestFiles(specs)
	if err != nil {
		return nil, err
	}
	docs := map[string][]testDocumentFile{}
	for _, key := range order {
		for _, path := range byKey[key] {
			up, err := uploadFileRef(c, path)
			if err != nil {
				return nil, fmt.Errorf("--test-file %s: %w", key, err)
			}
			docs[key] = append(docs[key], testDocumentFile{ObjectName: up.FileRef, FileName: up.FileName})
			fmt.Fprintf(stderr, "# uploaded %s -> %s (test document %s)\n", path, up.FileRef, key)
		}
	}
	return docs, nil
}

// testDocumentsHeader is the X-Test-Documents value for a single-node test. BC refuses
// the header without X-Test-Task-Id, so the CLI says it before uploading anything.
func testDocumentsHeader(c *client.Client, flags testFileFlags, testTaskID string, stderr io.Writer) (string, error) {
	if flags.empty() {
		return "", nil
	}
	if err := checkSingleNodeTestFiles(flags, testTaskID); err != nil {
		return "", err
	}
	docs, err := flags.build(c, stderr)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(docs)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
