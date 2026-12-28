package processors

import (
	"context"
	"errors"
	"image/jpeg"
	"io"
	"math"
	"os"
	"strconv"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

type thumbnail struct{}

func (thumbnail) Describe(c engine.Config, _ string) (engine.Spec, error) {
	if len(c) != 0 {
		return engine.Spec{}, errors.New("thumbnail takes no options")
	}
	return engine.Spec{Extension: ".jpg"}, nil
}

func (p thumbnail) Run(ctx context.Context, t engine.Task) error {
	if _, err := p.Describe(t.Config, ""); err != nil {
		return err
	}
	return transform(ctx, t, func(in, out *os.File, _ int64) error {
		args := []string{"-frames:v", "1", "-an", "-vf",
			`scale=w=min(640\,iw):h=min(640\,ih):force_original_aspect_ratio=decrease`,
			"-c:v", "mjpeg", "-q:v", "3", "-f", "mjpeg"}
		_, err := ffmpeg(ctx, in, &encode{output: out, options: args, autorotate: true})
		return err
	})
}

func (thumbnail) Validate(ctx context.Context, t engine.Task) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out, info, err := safefile.Open(t.Output)
	if err != nil {
		return err
	}
	defer out.Close()
	size := info.Size()
	if size > 2<<20 {
		return errors.New("thumbnail exceeds 2 MiB")
	}
	cfg, err := jpeg.DecodeConfig(out)
	if err != nil {
		return err
	}
	if cfg.Width < 1 || cfg.Width > 640 || cfg.Height < 1 || cfg.Height > 640 {
		return errors.New("invalid thumbnail dimensions")
	}
	// Compare long and short sides so display rotation is respected.
	w, _ := strconv.Atoi(t.Metadata["media.width"])
	h, _ := strconv.Atoi(t.Metadata["media.height"])
	if w > 0 && h > 0 {
		long := min(max(w, h), 640)
		short := float64(long) * float64(min(w, h)) / float64(max(w, h))
		if max(cfg.Width, cfg.Height) != long || math.Abs(float64(min(cfg.Width, cfg.Height))-short) > 1 {
			return errors.New("thumbnail does not match source dimensions")
		}
	}
	var end [2]byte
	if _, err := out.ReadAt(end[:], size-2); err != nil || end != [2]byte{0xff, 0xd9} {
		return errors.New("invalid JPEG end marker")
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := jpeg.Decode(out); err != nil {
		return err
	}
	return ctx.Err()
}
