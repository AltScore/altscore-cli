package cmd

import (
	"fmt"
	"regexp"
	"strings"
)

// The http task's `multipart` tree and `documents` list: which of their strings are
// templates, how refs inside them are rewritten, and the offline mirror of BC's rules
// (app/model/workflows_v2/http_multipart_parts.py and HttpDocumentRef in task.py).

const maxMultipartDepth = 5

var (
	multipartFileSourceKeys   = []string{"url", "documentId", "borrowerId", "documentKey", "base64"}
	storedDocumentSourceKeys  = []string{"documentId", "borrowerId", "documentKey"}
	httpDocumentSourceKeys    = []string{"url", "documentId", "borrowerId", "documentKey"}
	multipartObjectNameFormat = []string{"brackets", "dots"}
	multipartListNameFormat   = []string{"brackets", "dots", "emptyBrackets", "repeat"}
)

// httpTemplateField is one template-bearing string of an http task's multipart or documents.
type httpTemplateField struct {
	path   string         // e.g. multipart[0].list.each[1].text, for error messages
	holder map[string]any // the object holding the string, so a rewrite can write back in place
	key    string
	inList bool // inside a list's each / eachValue, where {{item...}} is the current element
}

func (f httpTemplateField) value() string {
	s, _ := f.holder[f.key].(string)
	return s
}

// httpTemplateFields lists the non-empty templates of `multipart` (at any depth) and
// `documents`, in document order. field, document, contentType, nameFormat, filter.key
// and documents[].key are literals, so they are not here.
func httpTemplateFields(task map[string]any) []httpTemplateField {
	var fields []httpTemplateField
	collect := func(path string, holder map[string]any, inList bool, keys ...string) {
		for _, key := range keys {
			if s, ok := holder[key].(string); ok && s != "" {
				fields = append(fields, httpTemplateField{path: path + "." + key, holder: holder, key: key, inList: inList})
			}
		}
	}
	collectFilter := func(path string, source map[string]any, inList bool) {
		collect(path+".filter", asMap(source["filter"]), inList, "equals")
	}

	for i, raw := range asSlice(task["documents"]) {
		document := asMap(raw)
		path := fmt.Sprintf("documents[%d]", i)
		collect(path, document, false, httpDocumentSourceKeys...)
		collectFilter(path, document, false)
	}

	var walkValue func(path string, value map[string]any, inList bool)
	walkParts := func(path string, raw any, inList bool) {
		for i, part := range asSlice(raw) {
			walkValue(fmt.Sprintf("%s[%d]", path, i), asMap(part), inList)
		}
	}
	walkValue = func(path string, value map[string]any, inList bool) {
		// An absent eachValue reads as an empty map: the end of the recursion.
		if len(value) == 0 {
			return
		}
		collect(path, value, inList, "text", "fileName")
		file := asMap(value["file"])
		collect(path+".file", file, inList, multipartFileSourceKeys...)
		collectFilter(path+".file", file, inList)
		walkParts(path+".object.parts", asMap(value["object"])["parts"], inList)
		list := asMap(value["list"])
		// What a list iterates belongs to the enclosing scope; only its elements see {{item}}.
		collect(path+".list", list, inList, "items")
		collect(path+".list.document", asMap(list["document"]), inList, storedDocumentSourceKeys...)
		walkParts(path+".list.each", list["each"], true)
		walkValue(path+".list.eachValue", asMap(list["eachValue"]), true)
	}
	walkParts("multipart", task["multipart"], false)
	return fields
}

// templateHead is the first segment of a placeholder's content: "item" for item, item.url
// and item[0].url.
func templateHead(inner string) string {
	if end := strings.IndexAny(inner, ".["); end >= 0 {
		return inner[:end]
	}
	return inner
}

// mapPlaceholders applies fn to every {{...}} that is a reference, leaving the list's own
// {{item...}} alone: it belongs to the list even when a node's ref is "item".
func (f httpTemplateField) mapPlaceholders(s string, fn func(match, inner string) string) string {
	return templatePlaceholderRegex.ReplaceAllStringFunc(s, func(match string) string {
		inner := strings.TrimSpace(strings.Trim(match, "{}"))
		if f.inList && templateHead(inner) == "item" {
			return match
		}
		return fn(match, inner)
	})
}

// dependencyPlaceholders returns the placeholders that may name another node. Literal text
// is left out: a fileName such as "end.pdf" is not a bare ref path, and reading it as one
// ordered the node after "end" (a cycle when the graph runs the other way).
func (f httpTemplateField) dependencyPlaceholders() string {
	var placeholders strings.Builder
	f.mapPlaceholders(f.value(), func(match, _ string) string {
		placeholders.WriteString(match)
		return match
	})
	return placeholders.String()
}

// rewriteRefs rewrites the field in place like body, and then spells a bare <alias>.<path>
// as task_outputs.<alias>.<path>: the server substitutes only the prefixed form, so a bare
// one would reach the runtime still naming the spec ref and resolve to nothing.
func (f httpTemplateField) rewriteRefs(refMap map[string]string, localMappings map[string]any) error {
	var firstErr error
	rewritten := f.mapPlaceholders(f.value(), func(match, _ string) string {
		if firstErr != nil {
			return match
		}
		out, err := rewriteRefsInTemplate(match, refMap, localMappings)
		if err != nil {
			firstErr = fmt.Errorf("%s: %w", f.path, err)
			return match
		}
		return prefixBareTaskRefs(out)
	})
	if firstErr != nil {
		return firstErr
	}
	f.holder[f.key] = rewritten
	return nil
}

// prefixBareTaskRefs spells every bare {{<alias>.<path>}} of an already rewritten template as
// {{task_outputs.<alias>.<path>}}. The server's apply substitutes only the prefixed form, so a
// bare one would reach the runtime still naming the spec-local ref and resolve to nothing. By
// now every surviving head is a spec ref, a server alias or a reserved scope (rewriteRefsInTemplate
// refuses anything else), and the runtime reads both spellings of an alias the same way.
// Only the exact shape the runtime expands (BC variable_resolver.BARE_ALIAS_PATTERN) is
// touched; any other placeholder is left as written.
var bareTaskRefRegex = regexp.MustCompile(`^[\w-]+\.[\w-]+(?:\.[\w-]+|\[\d+\]|\[\*\])*$`)

func prefixBareTaskRefs(s string) string {
	return templatePlaceholderRegex.ReplaceAllStringFunc(s, func(reference string) string {
		inner := strings.TrimSpace(strings.Trim(reference, "{}"))
		if !bareTaskRefRegex.MatchString(inner) || reservedMappingScopes[templateHead(inner)] {
			return reference
		}
		return "{{task_outputs." + inner + "}}"
	})
}

// preflightHttpDocuments checks the file filter of documents[]; the rest of a document is
// validated by the server oracle.
func preflightHttpDocuments(ref string, task map[string]any) error {
	for i, raw := range asSlice(task["documents"]) {
		document := asMap(raw)
		if document["filter"] == nil {
			continue
		}
		path := fmt.Sprintf("documents[%d]", i)
		if url, _ := document["url"].(string); strings.TrimSpace(url) != "" {
			return fmt.Errorf("node ref=%q: http task %s: filter only applies to a stored document "+
				"(documentId or borrowerId+documentKey), not to a url", ref, path)
		}
		if err := checkFileFilter(document["filter"]); err != nil {
			return fmt.Errorf("node ref=%q: http task %s: %w", ref, path, err)
		}
	}
	return nil
}

// preflightHttpMultipart mirrors BC's HttpMultipartPart / validate_multipart_parts so a
// malformed multipart fails here with a clear message instead of in the server oracle.
// Absent, null or [] is "no multipart".
func preflightHttpMultipart(ref string, task map[string]any) error {
	raw, present := task["multipart"]
	if !present || raw == nil {
		return nil
	}
	parts, ok := raw.([]any)
	if !ok {
		return fmt.Errorf(
			"node ref=%q: http task 'multipart' must be a list of parts "+
				"[{field, document | text | file | object | list, ...}], got %T", ref, raw)
	}
	if len(parts) == 0 {
		return nil
	}
	method := "GET"
	if m, _ := task["method"].(string); strings.TrimSpace(m) != "" {
		method = strings.ToUpper(strings.TrimSpace(m))
	}
	switch method {
	case "POST", "PUT", "PATCH":
	default:
		return fmt.Errorf(
			"node ref=%q: http task 'multipart' is sent as the request body, which a %s request "+
				"does not send. Use method POST, PUT or PATCH.", ref, method)
	}
	if b, _ := task["body"].(string); strings.TrimSpace(b) != "" {
		return fmt.Errorf(
			"node ref=%q: http task has both 'body' and 'multipart'. The multipart parts ARE the "+
				"body: leave 'body' empty and put plain form fields in text parts "+
				"({\"field\": \"...\", \"text\": \"{{inputs.x}}\"}).", ref)
	}
	checker := multipartChecker{documentKeys: map[string]bool{}}
	for _, d := range asSlice(task["documents"]) {
		if k, _ := asMap(d)["key"].(string); k != "" {
			checker.documentKeys[k] = true
		}
	}
	if err := checker.checkParts("multipart", parts, 1, false); err != nil {
		return fmt.Errorf("node ref=%q: http task %w", ref, err)
	}
	return nil
}

type multipartChecker struct {
	documentKeys map[string]bool // the task's declared documents[].key
}

// checkParts validates named parts. overDocument says the nearest enclosing list iterates a
// stored document's files, the only place where file.currentFile means something.
func (c multipartChecker) checkParts(path string, parts []any, depth int, overDocument bool) error {
	for i, raw := range parts {
		partPath := fmt.Sprintf("%s[%d]", path, i)
		part, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be an object {field, document | text | file | object | list, ...}, got %T", partPath, raw)
		}
		field, _ := part["field"].(string)
		if strings.TrimSpace(field) == "" || strings.ContainsAny(field, "\"\r\n") {
			return fmt.Errorf("%s.field must be a non-empty form field name without quotes or "+
				"line breaks (got %v)", partPath, part["field"])
		}
		if err := c.checkValue(partPath, fmt.Sprintf("%s (%q)", partPath, field), part, depth, overDocument); err != nil {
			return err
		}
	}
	return nil
}

// checkValue validates what a part (or a list's eachValue) sends. label is the path plus the
// field name when there is one.
func (c multipartChecker) checkValue(path, label string, value map[string]any, depth int, overDocument bool) error {
	if depth > maxMultipartDepth {
		return fmt.Errorf("%s: parts can be nested at most %d levels", label, maxMultipartDepth)
	}
	document, _ := value["document"].(string)
	hasDocument := strings.TrimSpace(document) != ""
	chosen := 0
	if hasDocument {
		chosen++
	}
	for _, key := range []string{"text", "file", "object", "list"} {
		if value[key] != nil {
			chosen++
		}
	}
	if chosen != 1 {
		return fmt.Errorf("%s needs exactly one of 'document' (a documents[].key; its file goes as a "+
			"file part), 'text' (a plain form field), 'file' (a file with its own source), 'object' "+
			"(named children) or 'list' (one entry per element)", label)
	}
	if text := value["text"]; text != nil {
		if _, isString := text.(string); !isString {
			return fmt.Errorf("%s: text must be a string template, got %T", label, text)
		}
	}
	if err := checkFileOnlyKeys(label, value, hasDocument); err != nil {
		return err
	}

	structured := map[string]map[string]any{}
	for _, key := range []string{"file", "object", "list"} {
		raw := value[key]
		if raw == nil {
			continue
		}
		m, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: %s must be an object, got %T", label, key, raw)
		}
		structured[key] = m
	}
	switch {
	case hasDocument:
		if !c.documentKeys[document] {
			return fmt.Errorf("%s sends document %q, which is not declared in the task's 'documents' "+
				"(declared keys: %v). Add {\"key\": %q, \"documentId\" | \"borrowerId\"+\"documentKey\" | "+
				"\"url\": ...} to 'documents', or give the part its own source with 'file'.",
				label, document, sortedKeys(c.documentKeys), document)
		}
	case structured["file"] != nil:
		return checkMultipartFile(label, structured["file"], overDocument)
	case structured["object"] != nil:
		object := structured["object"]
		parts, _ := object["parts"].([]any)
		if len(parts) == 0 {
			return fmt.Errorf("%s: object.parts must be a list with at least one part", label)
		}
		if err := checkNameFormat(label, "object", object, multipartObjectNameFormat); err != nil {
			return err
		}
		return c.checkParts(path+".object.parts", parts, depth+1, overDocument)
	case structured["list"] != nil:
		return c.checkList(path, label, structured["list"], depth)
	}
	return nil
}

func (c multipartChecker) checkList(path, label string, list map[string]any, depth int) error {
	if (list["items"] == nil) == (list["document"] == nil) {
		return fmt.Errorf("%s: list needs exactly one of 'items' (a template that yields an array) or "+
			"'document' (a stored document whose files are the elements)", label)
	}
	if items := list["items"]; items != nil {
		if _, isString := items.(string); !isString {
			return fmt.Errorf("%s: list.items must be a string template such as \"{{inputs.files}}\", got %T", label, items)
		}
	}
	if raw := list["document"]; raw != nil {
		source, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: list.document must be an object {documentId | borrowerId+documentKey}, got %T", label, raw)
		}
		count, err := countSources(source, storedDocumentSourceKeys)
		if err != nil {
			return fmt.Errorf("%s: list.document: %w", label, err)
		}
		if count != 1 {
			return fmt.Errorf("%s: list.document needs exactly one of documentId or borrowerId+documentKey", label)
		}
	}
	if err := checkOptionalBool(list, "required"); err != nil {
		return fmt.Errorf("%s: list.%w", label, err)
	}
	if err := checkNameFormat(label, "list", list, multipartListNameFormat); err != nil {
		return err
	}

	var each []any
	if raw := list["each"]; raw != nil {
		parts, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("%s: list.each must be a list of parts, got %T", label, raw)
		}
		each = parts
	}
	var eachValue map[string]any
	if raw := list["eachValue"]; raw != nil {
		value, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: list.eachValue must be an object {text | file | ...}, got %T", label, raw)
		}
		eachValue = value
	}
	if (len(each) > 0) == (eachValue != nil) {
		return fmt.Errorf("%s: list needs exactly one of 'each' (the named keys of every element) or "+
			"'eachValue' (every element is one plain value)", label)
	}
	hasKeys := len(each) > 0 || eachValue["object"] != nil || eachValue["list"] != nil
	if format, _ := list["nameFormat"].(string); hasKeys && (format == "emptyBrackets" || format == "repeat") {
		return fmt.Errorf("%s: list.nameFormat %q only names plain values: with keys, the receiver could "+
			"not tell which element each key belongs to. Use brackets or dots.", label, format)
	}

	overDocument := list["document"] != nil
	if eachValue != nil {
		valuePath := path + ".list.eachValue"
		return c.checkValue(valuePath, valuePath, eachValue, depth+1, overDocument)
	}
	return c.checkParts(path+".list.each", each, depth+1, overDocument)
}

// checkFileOnlyKeys validates the keys that describe a sent file: fileName and contentType
// go on a document or file part, allFiles only on a document part.
func checkFileOnlyKeys(label string, value map[string]any, hasDocument bool) error {
	isFile := hasDocument || value["file"] != nil
	for _, key := range []string{"fileName", "contentType"} {
		raw := value[key]
		if raw == nil {
			continue
		}
		if !isFile {
			if raw == "" || raw == false {
				continue
			}
			return fmt.Errorf("%s: %s only applies to a document part or a file part", label, key)
		}
		if _, isString := raw.(string); !isString {
			return fmt.Errorf("%s: %s must be a string, got %T", label, key, raw)
		}
	}
	allFiles := value["allFiles"]
	if hasDocument {
		if err := checkOptionalBool(value, "allFiles"); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
	} else if allFiles != nil && allFiles != "" && allFiles != false {
		return fmt.Errorf("%s: allFiles only applies to a document part; to send several files use a list", label)
	}
	return nil
}

func checkMultipartFile(label string, file map[string]any, overDocument bool) error {
	count, err := countSources(file, multipartFileSourceKeys)
	if err != nil {
		return fmt.Errorf("%s: file: %w", label, err)
	}
	if err := checkOptionalBool(file, "currentFile"); err != nil {
		return fmt.Errorf("%s: file.%w", label, err)
	}
	currentFile := file["currentFile"] == true
	if currentFile {
		count++
	}
	if count != 1 {
		return fmt.Errorf("%s: file needs exactly one source: url, documentId, borrowerId+documentKey, "+
			"base64 or currentFile (got %d)", label, count)
	}
	if currentFile && !overDocument {
		return fmt.Errorf("%s: file.currentFile only works in a list over a stored document (list.document)", label)
	}
	if err := checkOptionalBool(file, "required"); err != nil {
		return fmt.Errorf("%s: file.%w", label, err)
	}
	if file["filter"] == nil {
		return nil
	}
	if file["documentId"] == nil && file["borrowerId"] == nil {
		return fmt.Errorf("%s: file.filter only applies to a stored document (documentId or borrowerId+documentKey)", label)
	}
	if err := checkFileFilter(file["filter"]); err != nil {
		return fmt.Errorf("%s: file.%w", label, err)
	}
	return nil
}

// countSources counts the sources present among keys, borrowerId+documentKey being one. A
// key counts even when empty, as in BC: a template may resolve to "".
func countSources(source map[string]any, keys []string) (int, error) {
	count := 0
	for _, key := range keys {
		raw := source[key]
		if raw == nil {
			continue
		}
		if _, isString := raw.(string); !isString {
			return 0, fmt.Errorf("%s must be a string, got %T", key, raw)
		}
		if key != "documentKey" {
			count++
		}
	}
	if (source["borrowerId"] == nil) != (source["documentKey"] == nil) {
		return 0, fmt.Errorf("borrowerId and documentKey must be set together")
	}
	return count, nil
}

func checkFileFilter(raw any) error {
	filter, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("filter must be an object {key, equals}, got %T", raw)
	}
	if key, _ := filter["key"].(string); strings.TrimSpace(key) == "" {
		return fmt.Errorf("filter needs a key: label, fileName, extension, mimeType or metadata.<key>")
	}
	if equals := filter["equals"]; equals != nil {
		if _, isString := equals.(string); !isString {
			return fmt.Errorf("filter.equals must be a string, got %T", equals)
		}
	}
	return nil
}

func checkNameFormat(label, owner string, value map[string]any, allowed []string) error {
	raw := value["nameFormat"]
	if raw == nil {
		return nil
	}
	for _, format := range allowed {
		if raw == format {
			return nil
		}
	}
	return fmt.Errorf("%s: %s.nameFormat must be one of %s (got %v)", label, owner, strings.Join(allowed, ", "), raw)
}

func checkOptionalBool(value map[string]any, key string) error {
	if raw := value[key]; raw != nil {
		if _, isBool := raw.(bool); !isBool {
			return fmt.Errorf("%s must be true or false, got %T", key, raw)
		}
	}
	return nil
}
