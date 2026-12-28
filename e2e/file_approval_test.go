package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileChangedWhileAwaitingPermission(t *testing.T) {
	t.Parallel()
	const write = `{"path":"a.txt","content":"new\n"}`
	for _, tc := range []struct {
		name, tool, args, original, external string
	}{
		{"overwrite", "write_file", write, "old\n", "editor\n"},
		{"appeared", "write_file", write, "", "created by editor\n"},
		{"deleted", "write_file", write, "old\n", ""},
		// The match is still unique after the edit. Replanning would succeed.
		{"edit", "edit", `{"path":"a.txt","old_text":"old","new_text":"new"}`, "old\n", "editor\nold\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			llm := newMockLLM(t)
			llm.enqueue(callTool(tc.tool, tc.args), reply("Stopped."))
			a, sid, cwd := started(t, llm, askingUser)
			path := filepath.Join(cwd, "a.txt")
			if tc.original != "" {
				if err := os.WriteFile(path, []byte(tc.original), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			a.accepted(a.prompt(sid, "change the file"))
			req := a.permissionRequest()
			call := decodePermission(t, req).Subject.ToolCall
			if call == nil || len(diffContent(t, update{Content: call.Content})) != 1 {
				t.Fatal("missing file preview")
			}
			if tc.external == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.external), 0o600); err != nil {
				t.Fatal(err)
			}
			a.answer(req, selected(optionOfKind(t, req, "allow_once")))
			updates := filter(a.untilIdle(sid), "tool_call_update")
			if len(updates) == 0 {
				t.Fatal("missing tool call updates")
			}
			last := updates[len(updates)-1]
			if last.Status != "failed" || last.ToolCallID != call.ToolCallID || len(diffContent(t, last)) != 0 {
				t.Errorf("stale approval produced %v", kinds(updates))
			}
			got, err := os.ReadFile(path)
			if tc.external == "" {
				if !os.IsNotExist(err) {
					t.Errorf("deleted file was restored: %q, %v", got, err)
				}
			} else if err != nil || string(got) != tc.external {
				t.Errorf("file after stale approval = %q, %v", got, err)
			}
			msgs := llm.request(1).Messages
			result := msgs[len(msgs)-1]
			if result["role"] != "tool" || result["tool_call_id"] != "call_"+tc.tool || !strings.Contains(result["content"].(string), "re-read") {
				t.Fatalf("expected a tool result asking for a fresh read, got %v", result)
			}
		})
	}
}

func TestWriteFileCannotPreviewOversizedOriginal(t *testing.T) {
	t.Parallel()
	llm := newMockLLM(t)
	llm.enqueue(callTool("write_file", `{"path":"a.txt","content":"new"}`), reply("Stopped."))
	a, sid, cwd := started(t, llm)
	path := filepath.Join(cwd, "a.txt")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const size = 5<<20 + 1
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	a.accepted(a.prompt(sid, "write"))
	updates := filter(a.untilIdle(sid), "tool_call_update")
	if len(updates) != 1 || updates[0].Status != "failed" || !strings.Contains(string(updates[0].Content), "too large") {
		t.Errorf("expected failure before permission, got %v", kinds(updates))
	}
	if info, err := os.Stat(path); err != nil || info.Size() != size {
		t.Fatalf("original file changed: %v, %v", info, err)
	}
}
