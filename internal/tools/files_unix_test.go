//go:build unix

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWriteFileRejectsUnreadableOriginal(t *testing.T) {
	w := newWorkspace(t, Options{})
	path := w.write("a", "original")
	c, err := w.prepare("write_file", map[string]string{"path": "a", "content": "new"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Preview(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o200); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("process can read write-only files")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if got := c.Run(t.Context()); !got.Failed || !strings.Contains(got.Output, "re-read") {
		t.Fatalf("lost read access after preview: %+v", got)
	}
	if d, err := c.Preview(t.Context()); d != nil || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("unreadable original preview = %+v, %v", d, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatalf("write-only file changed: %q, %v", got, err)
	}
}

func TestFileToolsRejectFIFO(t *testing.T) {
	for _, name := range []string{"read_file", "write_file", "edit"} {
		t.Run(name, func(t *testing.T) {
			w := newWorkspace(t, Options{})
			p := filepath.Join(w.cwd, "pipe")
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Fatal(err)
			}
			// Keep both ends open so a broken implementation waits for data.
			keeper, err := os.OpenFile(p, os.O_RDWR|syscall.O_NONBLOCK, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer keeper.Close()
			call, err := w.prepare(name, map[string]string{"path": "pipe", "content": "x", "old_text": "x", "new_text": "y"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan Result, 1)
			go func() { done <- previewAndRun(ctx, call) }()
			select {
			case result := <-done:
				if !result.Failed || !strings.Contains(result.Output, "regular file") {
					t.Fatalf("FIFO was not rejected: %+v", result)
				}
			case <-time.After(time.Second):
				cancel()
				_ = keeper.Close()
				<-done
				t.Fatal("file tool blocked on a FIFO")
			}
		})
	}
}
