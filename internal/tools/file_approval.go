package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/anesthetised/acplause/internal/acp"
)

// filePreview binds the displayed diff to both versions of the file. An
// absent target and an existing empty file require different write checks.
type filePreview struct {
	original  []byte
	create    bool
	candidate string
	diff      acp.ToolCallContent
}

// fileCall computes a candidate once, before asking for permission. Replanning
// an edit at execution time could apply it to a different file version.
func (t target) fileCall(title, success string, allowCreate bool, candidate func(context.Context, string) (string, error)) *Call {
	var preview *filePreview
	c := &Call{Title: title, Locations: []string{t.abs}}
	c.preview = func(ctx context.Context) (*acp.ToolCallContent, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if preview != nil {
			return &preview.diff, nil
		}
		original, err := t.readFile(ctx, maxWriteSize)
		create := allowCreate && errors.Is(err, fs.ErrNotExist)
		if create {
			// A dangling symlink also fails to open with ErrNotExist.
			// Only a missing directory entry can be approved for creation.
			_, statErr := t.root.Lstat(t.rel)
			if statErr == nil {
				return nil, fmt.Errorf("cannot create %s: path already occupied", t.abs)
			}
			if !errors.Is(statErr, fs.ErrNotExist) {
				return nil, statErr
			}
		} else if err != nil {
			return nil, err
		}
		old := string(original)
		updated, err := candidate(ctx, old)
		if err != nil {
			return nil, err
		}
		diff := fileDiff(t.abs, old, !create, updated)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		preview = &filePreview{original: original, create: create, candidate: updated, diff: diff}
		return &preview.diff, nil
	}
	c.run = func(ctx context.Context) (string, error) {
		approved := preview
		preview = nil // even a cancelled or failed attempt consumes this snapshot
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if approved == nil {
			return "", errors.New("file change requires a successful preview; re-read the file and retry with new approval")
		}
		if err := t.writeFile(ctx, approved); err != nil {
			return "", err
		}
		c.diff = &approved.diff
		return success, nil
	}
	return c
}
