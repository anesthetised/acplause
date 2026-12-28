package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// openRegular checks the opened descriptor, not just its path: a file can
// be replaced between Stat and Open. Never truncate before this check.
func (t target) openRegular(ctx context.Context, flags int) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := t.root.OpenFile(t.rel, flags|nonblock, 0o644)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", t.abs)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// readFile is always bounded, even if the file grows after Stat: an unbounded
// read of a huge workspace file could exhaust memory before permission is asked.
func (t target) readFile(ctx context.Context, limit int64) ([]byte, error) {
	f, err := t.openRegular(ctx, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return t.readOpen(ctx, f, limit)
}

// readOpen bounds the read on the supplied descriptor, which may also be
// used for a subsequent write after verification.
func (t target) readOpen(ctx context.Context, f *os.File, limit int64) ([]byte, error) {
	stop := context.AfterFunc(ctx, func() { _ = f.Close() })
	defer stop()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is too large (max %d bytes)", t.abs, limit)
	}
	return data, err
}

// writeFile checks the original and writes the approved content on the same
// descriptor. Another writer can still race us after the byte comparison.
func (t target) writeFile(ctx context.Context, approved *filePreview) error {
	flags := os.O_RDWR
	if approved.create {
		if err := t.root.MkdirAll(filepath.Dir(t.rel), 0o755); err != nil {
			return fmt.Errorf("cannot create parents for %s; re-read the file and retry with new approval: %w", t.abs, err)
		}
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	f, err := t.openRegular(ctx, flags)
	if err != nil {
		return fmt.Errorf("cannot open %s as previewed; re-read the file and retry with new approval: %w", t.abs, err)
	}
	defer f.Close()
	if !approved.create {
		current, err := t.readOpen(ctx, f, maxWriteSize)
		if err != nil {
			return fmt.Errorf("cannot verify %s; re-read the file and retry with new approval: %w", t.abs, err)
		}
		if !bytes.Equal(current, approved.original) {
			return fmt.Errorf("%s changed since preview; re-read the file and retry with new approval", t.abs)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.Truncate(0); err != nil {
			return err
		}
	}
	// Once creation or truncation succeeds, complete the write even if
	// cancelled. Verification advanced the descriptor offset.
	if _, err := f.WriteAt([]byte(approved.candidate), 0); err != nil {
		return err
	}
	return f.Close()
}
