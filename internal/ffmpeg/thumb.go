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

// ThumbnailJob 은 썸네일(대표 이미지) 1장 추출 작업이다.
type ThumbnailJob struct {
	InputPath   string // 입력 영상 경로
	OutputPath  string // 출력 이미지 경로
	PositionSec int    // 추출 지점(초)
}

// ThumbnailResult 는 썸네일 추출 결과다.
type ThumbnailResult struct {
	OutputPath string // 생성된 이미지 경로
	FileSize   int64  // 이미지 파일 크기(바이트)
}

// RunThumbnail 은 영상의 특정 지점에서 정지 이미지 1장을 추출한다.
func (r *Runner) RunThumbnail(ctx context.Context, j *ThumbnailJob) (*ThumbnailResult, error) {
	if j.InputPath == "" || j.OutputPath == "" {
		return nil, fmt.Errorf("thumbnail input/output empty")
	}
	if err := os.MkdirAll(filepath.Dir(j.OutputPath), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir thumbnail dir: %w", err)
	}

	pos := max(0, j.PositionSec) // 음수 지점 방지

	// -ss 를 -i 앞에 두어 빠른 탐색, -frames:v 1 로 1프레임만, -q:v 2 는 고품질.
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

// CatalogJob 은 영상을 등분해 여러 장의 미리보기 이미지를 만드는 작업이다.
type CatalogJob struct {
	InputPath    string // 입력 영상 경로
	OutputDir    string // 출력 디렉터리
	FilenameBase string // 출력 파일명 접두(뒤에 _번호.확장자 가 붙음)
	Format       string // 이미지 포맷(기본 jpg)
	Count        int    // 만들 이미지 장수
	DurationSec  int64  // 영상 전체 길이(초). 등분 위치 계산에 사용.
}

// CatalogResult 는 카탈로그 생성 결과다.
type CatalogResult struct {
	OutputDir string // 출력 디렉터리
	FileCount int    // 실제로 만들어진 이미지 개수
	TotalSize int64  // 이미지 총 크기(바이트)
}

// RunCatalog 는 영상을 Count 등분한 각 지점에서 이미지를 1장씩 추출한다.
// 일부 프레임이 실패해도 계속 진행하며, 모두 실패한 경우에만 에러를 반환한다.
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

	// 장수에 맞춰 0패딩 자릿수를 정한다(예: 50장 → "%03d").
	pad := digits(j.Count)
	indexFormat := fmt.Sprintf("%%0%dd", pad)

	res := &CatalogResult{OutputDir: j.OutputDir}
	for i := range j.Count {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// i번째 이미지의 추출 지점: 전체 길이를 Count 등분한 위치.
		pos := j.DurationSec * int64(i) / int64(j.Count)
		index := fmt.Sprintf(indexFormat, i+1)
		outPath := filepath.Join(j.OutputDir, fmt.Sprintf("%s_%s.%s", j.FilenameBase, index, j.Format))

		thumbRes, err := r.RunThumbnail(ctx, &ThumbnailJob{
			InputPath:   j.InputPath,
			OutputPath:  outPath,
			PositionSec: int(pos),
		})
		// 한 장 실패는 치명적이지 않으므로 건너뛰고 계속한다.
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

// runOneShot 은 진행률 보고 없이 ffmpeg 를 한 번 실행하는 단순 실행기다.
// (썸네일·카탈로그처럼 짧게 끝나는 작업용)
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

// digits 는 카탈로그 파일명 번호의 0패딩 자릿수를 정한다(최소 2, 최대 4).
func digits(n int) int {
	if n < 10 {
		return 2
	}
	if n < 100 {
		return 3
	}
	return 4
}
