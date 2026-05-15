package ffmpeg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Result struct {
	ExitCode    int
	StderrTail  string
	OutputPaths []string
	OutputSizes []int64
}

type RunOptions struct {
	TotalSeconds int64
	OnProgress   func(percent int)
}

type Runner struct {
	binPath string
	logger  *slog.Logger
}

func NewRunner(binPath string, logger *slog.Logger) *Runner {
	return &Runner{binPath: binPath, logger: logger}
}

func (r *Runner) Run(ctx context.Context, job *Job, opts RunOptions) (*Result, error) {
	if len(job.OutputPaths) == 0 {
		return nil, fmt.Errorf("no output paths")
	}
	for _, p := range job.OutputPaths {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, fmt.Errorf("create output dir: %w", err)
		}
	}

	r.logger.Info("ffmpeg start",
		"bin", r.binPath,
		"input", job.InputPath,
		"outputs", job.OutputPaths,
		"totalSeconds", opts.TotalSeconds,
		"args", strings.Join(job.Args, " "),
	)
	startedAt := time.Now()

	cmd := exec.CommandContext(ctx, r.binPath, job.Args...)
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 30 * time.Second

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}

	tail := newTailBuffer(40)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			tail.Add(line)
			r.logger.Debug("ffmpeg stderr", "line", line)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		r.parseProgress(stdout, opts)
	}()

	waitErr := cmd.Wait()
	wg.Wait()

	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return &Result{ExitCode: -1, StderrTail: tail.String(), OutputPaths: job.OutputPaths}, fmt.Errorf("ffmpeg wait: %w", waitErr)
		}
	}

	res := &Result{
		ExitCode:    exitCode,
		StderrTail:  tail.String(),
		OutputPaths: job.OutputPaths,
		OutputSizes: make([]int64, len(job.OutputPaths)),
	}
	if exitCode == 0 {
		for i, p := range job.OutputPaths {
			if fi, err := os.Stat(p); err == nil {
				res.OutputSizes[i] = fi.Size()
			}
		}
	}
	r.logger.Info("ffmpeg done",
		"exitCode", exitCode,
		"outputs", job.OutputPaths,
		"outputSizes", res.OutputSizes,
		"elapsedMs", time.Since(startedAt).Milliseconds(),
	)
	return res, nil
}

func (r *Runner) parseProgress(stdout io.Reader, opts RunOptions) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 32*1024), 256*1024)

	totalUs := opts.TotalSeconds * 1_000_000
	lastPercent := -1

	for scanner.Scan() {
		line := scanner.Text()
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := line[:idx]
		val := line[idx+1:]

		if key != "out_time_us" && key != "out_time_ms" {
			continue
		}
		if opts.OnProgress == nil || totalUs <= 0 {
			continue
		}
		// ffmpeg는 out_time_us와 out_time_ms를 모두 마이크로초로 출력한다
		// (out_time_ms는 이름과 달리 ms가 아님). 따라서 단위 변환 없이 사용.
		us, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			continue
		}

		percent := max(0, min(99, int(us*100/totalUs)))
		if percent == lastPercent {
			continue
		}
		lastPercent = percent
		opts.OnProgress(percent)
	}
}

type tailBuffer struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

func (t *tailBuffer) Add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if len(t.lines) > t.max {
		t.lines = t.lines[len(t.lines)-t.max:]
	}
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}
