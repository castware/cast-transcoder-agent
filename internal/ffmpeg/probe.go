package ffmpeg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// ProbeResult 는 ffprobe 로 분석한 입력 영상의 메타데이터다.
type ProbeResult struct {
	DurationString string // 재생 시간 "HH:MM:SS"
	Seconds        int64  // 재생 시간(초, 반올림)
	Width          int    // 영상 가로 픽셀
	Height         int    // 영상 세로 픽셀
	FileSize       int64  // 파일 크기(바이트)
}

// Probe 는 ffprobe 를 실행해 입력 영상의 길이/해상도/크기를 분석한다.
func Probe(ctx context.Context, ffprobePath, inputPath string) (*ProbeResult, error) {
	// JSON 형식으로 포맷 정보와 스트림 정보를 함께 출력하게 한다.
	cmd := exec.CommandContext(ctx, ffprobePath,
		"-v", "error",
		"-hide_banner",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		inputPath,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffprobe: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}

	var raw struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
			Size     string `json:"size"`
		} `json:"format"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return nil, fmt.Errorf("decode ffprobe output: %w", err)
	}

	res := &ProbeResult{}

	// 재생 시간: 소수 초 문자열을 반올림해 정수 초로 변환.
	if raw.Format.Duration != "" {
		if d, err := strconv.ParseFloat(raw.Format.Duration, 64); err == nil && d > 0 {
			res.Seconds = int64(d + 0.5)
			res.DurationString = SecondsToHMS(res.Seconds)
		}
	}
	if raw.Format.Size != "" {
		if sz, err := strconv.ParseInt(raw.Format.Size, 10, 64); err == nil {
			res.FileSize = sz
		}
	}
	// 해상도: 첫 번째 유효한 비디오 스트림 기준.
	for _, s := range raw.Streams {
		if s.CodecType == "video" && s.Width > 0 && s.Height > 0 {
			res.Width = s.Width
			res.Height = s.Height
			break
		}
	}
	return res, nil
}

// SecondsToHMS 는 초 단위 시간을 "HH:MM:SS" 문자열로 변환한다. 음수는 0으로 본다.
func SecondsToHMS(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	h := seconds / 3600
	m := (seconds % 3600) / 60
	s := seconds % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}
