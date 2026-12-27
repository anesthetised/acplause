package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCoverageMatrix compares the inventories, including unsupported surfaces.
// Mentions in prose, links and historical notes cannot satisfy a missing row.
func TestCoverageMatrix(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("../..", path))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var schema struct {
		Defs map[string]struct {
			Method     string `json:"x-method"`
			Side       string `json:"x-side"`
			Properties map[string]json.RawMessage
			AnyOf      []struct {
				Title      string
				Properties struct {
					SessionUpdate struct{ Const string } `json:"sessionUpdate"`
				}
			}
		} `json:"$defs"`
	}
	if err := json.Unmarshal([]byte(read("testdata/schema/v2/schema.json")), &schema); err != nil {
		t.Fatal(err)
	}

	// Requests and responses share a method. x-side names the receiver
	// of the request or notification, including for response definitions.
	methods := map[string]string{}
	directions := map[string]string{"agent": "client→agent", "client": "agent→client", "protocol": "both"}
	capabilities := map[string]string{}
	for name, def := range schema.Defs {
		if def.Method != "" {
			dir := directions[def.Side]
			if prior := methods[def.Method]; dir == "" || prior != "" && prior != dir {
				t.Fatalf("unexpected x-side %q on %s", def.Side, name)
			}
			methods[def.Method] = dir
		}
		if strings.HasSuffix(name, "Capabilities") {
			for field := range def.Properties {
				if field != "_meta" {
					capabilities[name+"."+field] = ""
				}
			}
		}
	}
	updates := map[string]string{}
	for i, variant := range schema.Defs["SessionUpdate"].AnyOf {
		name := variant.Properties.SessionUpdate.Const
		if name == "" && variant.Title == "other" {
			continue // Open fallback. Its "not" clause repeats all known tags.
		}
		if _, seen := updates[name]; name == "" || seen {
			t.Fatalf("missing or duplicate SessionUpdate discriminator %q at anyOf[%d]", name, i)
		}
		updates[name] = ""
	}

	matrix := read("docs/testing/acp-v2-coverage.md")
	// A pin can change behavior without adding a method or variant.
	pin := read("testdata/schema/v2/VERSION")
	intro, _, _ := strings.Cut(matrix, "\n## ")
	for _, field := range []string{"commit", "schema"} {
		value := regexp.MustCompile(`(?m)^` + field + `:\s+(\S+)`).FindStringSubmatch(pin)
		if len(value) != 2 || !strings.Contains(intro, value[1]) {
			t.Errorf("matrix must reference the pinned %s from VERSION", field)
		}
	}
	checkMatrixRows(t, matrix, "Method", methods)
	checkMatrixRows(t, matrix, "Variant", updates)
	checkMatrixRows(t, matrix, "Capability", capabilities)
	checkEvidencePaths(t, matrix)
	checkEvidencePaths(t, read("docs/testing/acp-v2-field-audit.md"))
}

// Each inventory uses one code span per key and a status and evidence cell.
// Consume each expected name once so a duplicate cannot mask a missing row.
func checkMatrixRows(t *testing.T, matrix, column string, want map[string]string) {
	t.Helper()
	if len(want) == 0 {
		t.Fatalf("no %s entries found in schema", column)
	}
	_, rows, ok := strings.Cut(matrix, "| "+column+" |")
	if !ok {
		t.Fatalf("missing %s table", column)
	}
	_, rows, _ = strings.Cut(rows, "\n") // rest of header
	_, rows, _ = strings.Cut(rows, "\n") // separator
	columns := 3
	if column == "Method" {
		columns++ // direction
	}
	for line := range strings.Lines(rows) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			break
		}
		body, closed := strings.CutSuffix(line[1:], "|")
		cells := strings.Split(body, "|")
		if !closed || len(cells) != columns {
			t.Errorf("malformed %s row: %s", column, line)
			continue
		}
		key := strings.TrimSpace(cells[0])
		name := strings.Trim(key, "`")
		direction, ok := want[name]
		if !ok || key != "`"+name+"`" {
			t.Errorf("unexpected or duplicate %s row %q", column, key)
			continue
		}
		delete(want, name)
		if direction != "" && direction != strings.TrimSpace(cells[1]) {
			t.Errorf("%s: want direction %s", name, direction)
		}
		status, evidence := strings.TrimSpace(cells[columns-2]), strings.TrimSpace(cells[columns-1])
		if status == "" || evidence == "" {
			t.Errorf("%s: missing status or rationale", name)
		}
		if strings.HasPrefix(status, "Covered") && !strings.Contains(evidence, "_test.go") {
			t.Errorf("%s: covered row needs test evidence", name)
		}
	}
	for name := range want {
		t.Errorf("missing %s row for %s", column, name)
	}
}

// Go paths in code spans are repository-relative. Local Markdown links
// are relative to the document, including the links in the historical audit.
func checkEvidencePaths(t *testing.T, doc string) {
	t.Helper()
	check := func(path string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Error(err)
		} else if !info.Mode().IsRegular() {
			t.Errorf("expected a file at %s", path)
		}
	}
	for _, match := range regexp.MustCompile("`([^`\\s]+\\.go)`").FindAllStringSubmatch(doc, -1) {
		check(filepath.Join("../..", match[1]))
	}
	for _, match := range regexp.MustCompile(`\]\(([^)#]+)`).FindAllStringSubmatch(doc, -1) {
		if !strings.Contains(match[1], "://") {
			check(filepath.Join("../../docs/testing", match[1]))
		}
	}
}
