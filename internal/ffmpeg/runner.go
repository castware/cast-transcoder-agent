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

// Result 는 ffmpeg 실행 결과다.
type Result struct {
	ExitCode    int      // ffmpeg 종료 코드(0이면 성공, -1은 wait 실패)
	StderrTail  string   // stderr 마지막 줄들(오류 분석용)
	OutputPaths []string // 출력 파일 경로 목록
	OutputSizes []int64  // 출력 파일 크기(성공 시에만 채워짐, OutputPaths 와 같은 순서)
}

// RunOptions 는 ffmpeg 실행 시 진행률 처리 옵션이다.
type RunOptions struct {
	TotalSeconds int64             // 입력 영상 전체 길이(초). 진행률 % 계산의 분모.
	OnProgress   func(percent int) // 진행률(0~99)이 바뀔 때 호출되는 콜백. nil 이면 미보고.
}

// Runner 는 ffmpeg 실행파일을 실행하는 래퍼다.
type Runner struct {
	binPath string // ffmpeg 실행파일 경로
	logger  *slog.Logger
}

// NewRunner 는 Runner 를 생성한다.
func NewRunner(binPath string, logger *slog.Logger) *Runner {
	return &Runner{binPath: binPath, logger: logger}
}

// Run 은 트랜스코딩 Job 을 실행한다.
// stderr 는 마지막 줄들을 모으고, stdout 의 -progress 출력은 파싱해 진행률 콜백을 호출한다.
// ctx 취소 시 ffmpeg 에 SIGTERM 을 보내 중단한다.
func (r *Runner) Run(ctx context.Context, job *Job, opts RunOptions) (*Result, error) {
	if len(job.OutputPaths) == 0 {
		return nil, fmt.Errorf("no output paths")
	}
	// 출력 디렉터리를 미리 만든다.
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
	// ctx 취소 시 강제 Kill 대신 SIGTERM 으로 우아하게 중단시킨다.
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	// SIGTERM 후 30초 안에 끝나지 않으면 강제 종료한다.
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

	tail := newTailBuffer(40) // stderr 마지막 40줄 보관
	var wg sync.WaitGroup

	// stderr 읽기 고루틴: 모든 줄을 tail 에 모으고 debug 로그로 남긴다.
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

	// stdout 읽기 고루틴: -progress 출력을 파싱해 진행률 콜백을 호출한다.
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.parseProgress(stdout, opts)
	}()

	// 프로세스 종료를 기다린 뒤, 파이프 읽기 고루틴이 끝나길 기다린다.
	waitErr := cmd.Wait()
	wg.Wait()

	// 종료 코드 판별: ExitError 면 코드 추출, 그 외 오류는 -1 과 함께 에러 반환.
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
	// 성공한 경우에만 출력 파일 크기를 측정한다.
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

// parseProgress 는 ffmpeg 의 -progress 출력(key=value 줄들)을 읽어
// 처리 위치 대비 진행률(0~99%)을 계산하고, 값이 바뀔 때마다 OnProgress 콜백을 호출한다.
func (r *Runner) parseProgress(stdout io.Reader, opts RunOptions) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 32*1024), 256*1024)

	totalUs := opts.TotalSeconds * 1_000_000 // 전체 길이를 마이크로초로
	lastPercent := -1

	for scanner.Scan() {
		line := scanner.Text()
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := line[:idx]
		val := line[idx+1:]

		// 처리 위치를 나타내는 키만 사용한다.
		if key != "out_time_us" && key != "out_time_ms" {
			continue
		}
		// 콜백이 없거나 전체 길이를 모르면 진행률 계산 불가.
		if opts.OnProgress == nil || totalUs <= 0 {
			continue
		}
		// ffmpeg는 out_time_us와 out_time_ms를 모두 마이크로초로 출력한다
		// (out_time_ms는 이름과 달리 ms가 아님). 따라서 단위 변환 없이 사용.
		us, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			continue
		}

		// 0~99% 로 제한(100%는 success 보고 시점에 별도 처리).
		percent := max(0, min(99, int(us*100/totalUs)))
		// 같은 % 면 콜백 중복 호출을 생략한다.
		if percent == lastPercent {
			continue
		}
		lastPercent = percent
		opts.OnProgress(percent)
	}
}

// tailBuffer 는 최근 max 줄만 유지하는 동시성 안전 링버퍼다(stderr 꼬리 보관용).
type tailBuffer struct {
	mu    sync.Mutex
	lines []string
	max   int
}

// newTailBuffer 는 최대 max 줄을 보관하는 tailBuffer 를 만든다.
func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

// Add 는 한 줄을 추가하고, max 를 넘으면 오래된 줄을 버린다.
func (t *tailBuffer) Add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if len(t.lines) > t.max {
		t.lines = t.lines[len(t.lines)-t.max:]
	}
}

// String 은 보관 중인 줄들을 개행으로 이어 반환한다.
func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}
