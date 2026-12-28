package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anesthetised/acplause/internal/acp"
)

var editBatchSpec = Spec{
	Name:        "edit_batch",
	Kind:        acp.ToolEdit,
	Description: "Apply 1..50 exact replacements in order to one existing UTF-8 file, with one approved diff. Each old_text must occur exactly once at its step. Input and final output are capped at 5 MiB. A changed file requires re-reading and new approval. Unavailable in Plan mode.",
	Parameters: []byte(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Existing file, relative to cwd or absolute within a workspace root"},
			"edits": {
				"type": "array", "minItems": 1, "maxItems": 50,
				"items": {
					"type": "object",
					"properties": {
						"old_text": {"type": "string", "minLength": 1, "description": "Exact text occurring once in the candidate at this step"},
						"new_text": {"type": "string", "description": "Replacement text; an explicit empty string deletes the match"}
					},
					"required": ["old_text", "new_text"]
				}
			}
		},
		"required": ["path", "edits"]
	}`),
}

type batchEdit struct {
	OldText *string `json:"old_text"`
	NewText *string `json:"new_text"`
}

type editBatchArgs struct {
	Path  string      `json:"path"`
	Edits []batchEdit `json:"edits"`
}

func (tb *Toolbox) editBatch(args editBatchArgs) (*Call, error) {
	t, err := tb.roots.resolve(args.Path)
	if err != nil {
		return nil, err
	}
	if len(args.Edits) < 1 || len(args.Edits) > 50 {
		return nil, errors.New("edits must contain 1..50 replacements")
	}
	for i, edit := range args.Edits {
		if edit.OldText == nil || *edit.OldText == "" || edit.NewText == nil {
			return nil, fmt.Errorf("edit %d requires nonempty old_text and explicit string new_text", i+1)
		}
	}
	return t.fileCall("Batch edit "+args.Path, "Batch edited "+t.abs, false, func(ctx context.Context, content string) (string, error) {
		if !utf8.ValidString(content) {
			return "", fmt.Errorf("%s is not valid UTF-8", args.Path)
		}
		return batchCandidate(ctx, content, args.Edits)
	}), nil
}

// batchCandidate validates all replacements before any file can be written.
// Only input and final file sizes are capped; temporary growth may be undone
// by a later edit. The edit count bounds the number of replacement passes.
func batchCandidate(ctx context.Context, content string, edits []batchEdit) (string, error) {
	for i, edit := range edits {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		first := strings.Index(content, *edit.OldText)
		if first < 0 || first != strings.LastIndex(content, *edit.OldText) {
			return "", fmt.Errorf("edit %d: old_text must occur exactly once in the candidate; re-read the file and provide a unique exact match", i+1)
		}
		content = strings.Replace(content, *edit.OldText, *edit.NewText, 1)
	}
	if len(content) > maxWriteSize {
		return "", fmt.Errorf("final content is too large (max %d bytes)", maxWriteSize)
	}
	return content, ctx.Err()
}
