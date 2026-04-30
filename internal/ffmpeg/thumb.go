package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"castware.com/transcoding-agent/internal/util"
)

type ThumbnailJob struct {
	InputPath  string
	OutputPath string
	PositionSec int
}

type ThumbnailResult struct {
	OutputPath string
	FileSize   int64
}

func (r *Runner) RunThumbnail(ctx context.Context, j *ThumbnailJob) (*ThumbnailResult, error) {
	if j.InputPath == "" || j.OutputPath == "" {
		return nil, fmt.Errorf("thumbnail input/output empty")
	}
	if err := os.MkdirAll(filepath.Dir(j.OutputPath), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir thumbnail dir: %w", err)
	}

	pos := max(0, j.PositionSec)

	args := []string{
		"-y",
		"-hide_banner",
		"-loglevel", "warning",
		"-ss", strconv.Itoa(pos),
		"-i", j.InputPath,
		"-frames:v", "1",
		"-q:v", "2",
		j.OutputPath,
	}

	r.logger.Info("thumbnail start", "input", j.InputPath, "output", j.OutputPath, "positionSec", pos)
	if err := r.runOneShot(ctx, args); err != nil {
		return nil, err
	}

	fi, err := os.Stat(j.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("stat thumbnail output: %w", err)
	}
	return &ThumbnailResult{OutputPath: j.OutputPath, FileSize: fi.Size()}, nil
}

type CatalogJob struct {
	InputPath    string
	OutputDir    string
	FilenameBase string
	Format       string
	Count        int
	DurationSec  int64
}

type CatalogResult struct {
	OutputDir string
	FileCount int
	TotalSize int64
}

func (r *Runner) RunCatalog(ctx context.Context, j *CatalogJob) (*CatalogResult, error) {
	if j.Count <= 0 {
		return nil, fmt.Errorf("catalog count must be > 0")
	}
	if j.DurationSec <= 0 {
		return nil, fmt.Errorf("catalog duration must be > 0")
	}
	if j.Format == "" {
		j.Format = "jpg"
	}
	if err := os.MkdirAll(j.OutputDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir catalog dir: %w", err)
	}

	pad := digits(j.Count)
	indexFormat := fmt.Sprintf("%%0%dd", pad)

	res := &CatalogResult{OutputDir: j.OutputDir}
	for i := range j.Count {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		pos := j.DurationSec * int64(i) / int64(j.Count)
		index := fmt.Sprintf(indexFormat, i+1)
		outPath := filepath.Join(j.OutputDir, fmt.Sprintf("%s_%s.%s", j.FilenameBase, index, j.Format))

		thumbRes, err := r.RunThumbnail(ctx, &ThumbnailJob{
			InputPath:   j.InputPath,
			OutputPath:  outPath,
			PositionSec: int(pos),
		})
		if err != nil {
			r.logger.Warn("catalog frame failed; continuing", "index", i+1, "err", err)
			continue
		}
		res.FileCount++
		res.TotalSize += thumbRes.FileSize
	}
	if res.FileCount == 0 {
		return res, fmt.Errorf("catalog produced no frames (all %d attempts failed)", j.Count)
	}
	return res, nil
}

func (r *Runner) runOneShot(ctx context.Context, args []string) error {
	cmd := exec.CommandContext(ctx, r.binPath, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w (stderr: %s)", err, util.Truncate(stderr.String(), 512))
	}
	return nil
}

func digits(n int) int {
	if n < 10 {
		return 2
	}
	if n < 100 {
		return 3
	}
	return 4
}
