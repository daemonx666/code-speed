package source

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/daemonx666/code-speed/internal/source/zstdread"
)

// ReadSessionLog reads complete records in a regular log inside root.
// os.Root keeps a replaced file or directory symlink inside the configured root.
func ReadSessionLog(ctx context.Context, root, path string, line func([]byte)) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return fs.ErrNotExist
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return fs.ErrNotExist
	}
	f, err := dir.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil || !info.Mode().IsRegular() {
		return fs.ErrNotExist
	}
	var input io.Reader = f
	if strings.HasSuffix(path, ".zst") {
		decoder, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(zstdread.MaxOut))
		if err != nil {
			return err
		}
		defer decoder.Close()
		input = decoder
	}
	r := bufio.NewReaderSize(input, 128<<10)
	var partial []byte
	skip := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := r.ReadSlice('\n')
		if len(b)+len(partial) > MaxLine {
			partial, skip = nil, true
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if !skip {
				partial = append(partial, b...)
			}
			continue
		}
		if !skip && (len(b) > 0 || len(partial) > 0) {
			if len(partial) > 0 {
				b = append(partial, b...)
			}
			if IsObject(b) {
				line(b)
			}
		}
		partial, skip = partial[:0], false
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
