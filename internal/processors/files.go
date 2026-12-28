// Package processors implements Conduit's built-in file and media operations.
package processors

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"conduit/internal/engine"
)

func New() engine.Registry {
	return engine.Registry{
		"file.copy":       fileOp{},
		"file.gzip":       fileOp{compress: true},
		"media.transcode": transcode{},
		"media.thumbnail": thumbnail{},
	}
}

// Paths are rooted by the caller, and may themselves be pinned /proc/self/fd
// references. Check the opened descriptor, not a separate stat of the path.
func openRegular(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// Always create a distinct file, including when a processor is used directly.
func transform(ctx context.Context, t engine.Task, process func(in, out *os.File, size int64) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, size, err := openRegular(t.Input)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(t.Output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(t.Output)
		}
	}()
	if err := process(in, out, size); err != nil {
		return err
	}
	return ctx.Err()
}

type fileOp struct{ compress bool }

func (f fileOp) Describe(config engine.Config, ext string) (engine.Spec, error) {
	if len(config) != 0 {
		return engine.Spec{}, errors.New("file operations take no options")
	}
	if f.compress {
		return engine.Spec{Extension: ext + ".gz"}, nil
	}
	return engine.Spec{Extension: ext, Passthrough: true}, nil
}

const blockSize = 128 << 10

func (f fileOp) Run(ctx context.Context, t engine.Task) error {
	if _, err := f.Describe(t.Config, ""); err != nil {
		return err
	}
	return transform(ctx, t, func(in, out *os.File, size int64) error {
		var dst io.Writer = out
		var compressed *gzip.Writer
		if f.compress {
			compressed = gzip.NewWriter(out)
			dst = compressed
		}
		buf := make([]byte, blockSize)
		var done int64
		for done < size {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := io.ReadFull(in, buf[:min(int64(len(buf)), size-done)])
			if err != nil {
				return err
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if t.Progress != nil {
				t.Progress(float64(done) / float64(size))
			}
		}
		if compressed != nil {
			return compressed.Close()
		}
		return nil
	})
}

func (f fileOp) Validate(ctx context.Context, t engine.Task) error {
	out, size, err := openRegular(t.Output)
	if err != nil {
		return err
	}
	defer out.Close()
	var result io.Reader = out
	var compressed *bufio.Reader
	if f.compress {
		compressed = bufio.NewReader(out)
		gz, err := gzip.NewReader(compressed)
		if err != nil {
			return err
		}
		defer gz.Close()
		// The processor emits exactly one member, never concatenated data.
		gz.Multistream(false)
		result = gz
	}
	var src *os.File
	var expected []byte
	if !f.compress || t.Original {
		in, originalSize, err := openRegular(t.Input)
		if err != nil {
			return err
		}
		defer in.Close()
		if !f.compress && size != originalSize {
			return errors.New("copy size differs from source")
		}
		src = in
		expected = make([]byte, blockSize)
	}
	// Read through EOF (including gzip trailers and checksums). When gzip
	// consumed a private intermediate only stream integrity is verifiable.
	buf := make([]byte, blockSize)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := result.Read(buf)
		if src != nil {
			if _, e := io.ReadFull(src, expected[:n]); e != nil || !bytes.Equal(buf[:n], expected[:n]) {
				return errors.New("output differs from source")
			}
		}
		if err == io.EOF {
			if compressed != nil {
				if _, err := compressed.ReadByte(); err != io.EOF {
					return errors.New("unexpected data after gzip member")
				}
			}
			if src != nil {
				if _, err := src.Read(expected[:1]); err != io.EOF {
					return errors.New("output shorter than source")
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}
