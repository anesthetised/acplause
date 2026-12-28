package tools

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anesthetised/acplause/internal/acp"
)

func TestFileApproval(t *testing.T) {
	for _, tool := range []string{"write_file", "edit"} {
		for _, scenario := range []string{"approved", "no preview", "changed", "deleted", "cancelled"} {
			t.Run(tool+"/"+scenario, func(t *testing.T) {
				w := newWorkspace(t, Options{})
				const original = "one\n"
				path := w.write("a", original)
				args := map[string]string{"path": "a", "content": "ONE\n", "old_text": "one", "new_text": "ONE"}
				c, err := w.prepare(tool, args)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var preview *acp.ToolCallContent
				if scenario != "no preview" {
					preview, err = c.Preview(ctx)
					if err != nil || preview == nil || preview.Patch == nil {
						t.Fatalf("preview = %+v, %v", preview, err)
					}
				}
				want := original
				switch scenario {
				case "changed":
					// The match is still unique, but applying it would change
					// a different version of the file than the one approved.
					want = "editor\none\n"
					w.write("a", want)
					if again, err := c.Preview(ctx); err != nil || !reflect.DeepEqual(preview, again) {
						t.Fatalf("preview changed while awaiting approval: %+v, %v", again, err)
					}
				case "deleted":
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				case "cancelled":
					cancel()
				}
				got := c.Run(ctx)
				if scenario == "approved" {
					want = "ONE\n"
					if got.Failed || !reflect.DeepEqual(got.Diff, preview) {
						t.Fatalf("result does not match preview: %+v", got)
					}
				} else if !got.Failed || got.Diff != nil {
					t.Fatalf("unexpected success: %+v", got)
				}
				if scenario == "deleted" {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatalf("deleted file recreated: %v", err)
					}
				} else if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Fatalf("file = %q, %v, want %q", data, err, want)
				}
				w.write("a", original)
				if retry := c.Run(t.Context()); !retry.Failed || !strings.Contains(retry.Output, "preview") {
					t.Fatalf("approval survived execution attempt: %+v", retry)
				}
			})
		}
	}
}

func TestWriteFileCreationRequiresFreePath(t *testing.T) {
	for _, scenario := range []string{"empty file", "file", "dangling symlink"} {
		t.Run(scenario, func(t *testing.T) {
			w := newWorkspace(t, Options{})
			path := filepath.Join(w.cwd, "a")
			c, err := w.prepare("write_file", map[string]string{"path": "a", "content": "new"})
			if err != nil {
				t.Fatal(err)
			}
			if preview, err := c.Preview(t.Context()); err != nil || preview == nil || len(preview.Changes) != 1 || preview.Changes[0].Operation != acp.DiffAdd {
				t.Fatalf("add preview = %+v, %v", preview, err)
			}
			want := "editor"
			switch scenario {
			case "dangling symlink":
				if err := testSymlink(t, "missing", path); err != nil {
					t.Fatal(err)
				}
			case "empty file":
				want = ""
				fallthrough
			case "file":
				w.write("a", want)
			}
			if got := c.Run(t.Context()); !got.Failed || got.Diff != nil || !strings.Contains(got.Output, "re-read") {
				t.Fatalf("creation did not fail closed: %+v", got)
			}
			if scenario == "dangling symlink" {
				if _, err := os.Stat(filepath.Join(w.cwd, "missing")); !os.IsNotExist(err) {
					t.Fatalf("wrote through dangling symlink: %v", err)
				}
				if preview, err := c.Preview(t.Context()); err == nil || preview != nil {
					t.Fatalf("dangling link accepted as absent: %+v, %v", preview, err)
				}
			} else if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Fatalf("file = %q, %v, want %q", got, err, want)
			}
		})
	}
}

func TestWriteFileRejectsOversizedOriginal(t *testing.T) {
	w := newWorkspace(t, Options{})
	path := w.write("a", strings.Repeat("x", maxWriteSize+1))
	c, err := w.prepare("write_file", map[string]string{"path": "a", "content": "new"})
	if err != nil {
		t.Fatal(err)
	}
	if d, err := c.Preview(t.Context()); err == nil || d != nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized original preview = %+v, %v", d, err)
	}
	if got := c.Run(t.Context()); !got.Failed || got.Diff != nil {
		t.Fatalf("failed preview permitted write: %+v", got)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != maxWriteSize+1 {
		t.Fatalf("oversized original changed: %v, %v", info, err)
	}
}
