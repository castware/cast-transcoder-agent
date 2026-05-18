// Package ffmpeg 는 ffmpeg/ffprobe 명령행 인자 구성과 실행을 담당한다.
// 이 파일(builder.go)은 작업 정보로부터 ffmpeg 인자 배열을 만드는 역할을 한다.
package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"

	"castware.com/transcoding-agent/internal/api"
)

// OutputSpec 은 출력 1개를 만들기 위한 입력 쌍이다.
// Detail(저장 경로 등)과 Item(인코딩 옵션·프리셋)을 함께 묶는다.
type OutputSpec struct {
	Detail *api.JobDetail
	Item   *api.ProfileItem
}

// Job 은 ffmpeg 한 번 실행으로 만들 작업이다.
// 입력 1개로 여러 출력을 동시에 인코딩한다.
type Job struct {
	InputPath   string   // 입력 영상 경로
	OutputPaths []string // 출력 영상 경로 목록 (Args 안의 출력 순서와 일치)
	PresetIDs   []int64  // 각 출력에 대응하는 프리셋 ID (OutputPaths 와 같은 순서)
	Args        []string // ffmpeg 에 넘길 전체 인자 배열
}

// FilterPolicy 는 영상 회전/화면비 처리 기본 정책이다.
// 프리셋 항목(ProfileItem)에 개별 값이 있으면 그쪽이 우선한다.
type FilterPolicy struct {
	RotationMode    string // 회전 모드: auto | ignore | force
	ForceTranspose  int    // force 모드일 때 ffmpeg transpose 값 (0~3)
	AspectRatioMode string // 화면비 모드: fit | fill | stretch
}

// BuildOptions 는 BuildJob 호출 시 적용할 옵션이다.
type BuildOptions struct {
	Policy FilterPolicy
}

// BuildJob 은 입력 경로와 출력 명세 목록으로부터 ffmpeg 실행용 Job 을 만든다.
// 입력 1개 → 출력 N개 구조의 단일 ffmpeg 명령을 구성한다.
func BuildJob(inputPath string, outputs []OutputSpec, opts BuildOptions) (*Job, error) {
	if len(outputs) == 0 {
		return nil, fmt.Errorf("no outputs")
	}

	// 공통 입력측 인자.
	// -y: 출력 덮어쓰기, -hide_banner/-nostats: 불필요한 출력 억제,
	// -loglevel warning: 경고 이상만 stderr, -progress pipe:1: 진행률을 stdout 으로 보고.
	args := []string{
		"-y",
		"-hide_banner",
		"-nostats",
		"-loglevel", "warning",
		"-progress", "pipe:1",
	}
	// -noautorotate는 입력옵션이라 단일 ffmpeg 호출당 1개만 적용 가능.
	// 다중 프리셋이 회전 모드가 달라도 입력은 공유하므로 정렬상 첫 항목 기준.
	rotationMode := opts.Policy.RotationMode
	if outputs[0].Item != nil && strings.TrimSpace(outputs[0].Item.RotationMode) != "" {
		rotationMode = outputs[0].Item.RotationMode
	}
	if strings.EqualFold(rotationMode, "ignore") {
		args = append(args, "-noautorotate")
	}
	args = append(args, "-i", inputPath)

	outputPaths := make([]string, 0, len(outputs))
	presetIDs := make([]int64, 0, len(outputs))

	// 출력별로 필터/코덱/포맷 인자를 만들고 출력 경로를 붙인다.
	for _, o := range outputs {
		d := o.Detail
		item := o.Item
		if d == nil || item == nil {
			return nil, fmt.Errorf("output spec has nil detail or item")
		}
		outputPath := filepath.Join(d.VideoBasePath, d.VideoSubPath, d.VideoFilename)

		preset := &item.Preset

		// 기본 정책에 프리셋 항목의 개별 설정을 덮어쓴다.
		itemPolicy := opts.Policy
		if m := strings.TrimSpace(item.RotationMode); m != "" {
			itemPolicy.RotationMode = m
		}
		if m := strings.TrimSpace(item.AspectRatioMode); m != "" {
			itemPolicy.AspectRatioMode = m
		}

		// 영상 필터(-vf): 회전 + 스케일/패딩/크롭.
		if vf := buildVideoFilter(preset, itemPolicy); vf != "" {
			args = append(args, "-vf", vf)
		}

		args = append(args, buildVideoCodecArgs(preset)...)
		args = append(args, buildAudioCodecArgs(preset)...)

		// 컨테이너 포맷 강제 지정(예: mp4).
		if preset.Format != "" {
			args = append(args, "-f", preset.Format)
		}

		// 프리셋의 추가 명령어. 입력측·출력 충돌 인자를 걸러낸 뒤 붙인다.
		if preset.ExtraCommand != nil && strings.TrimSpace(*preset.ExtraCommand) != "" {
			args = append(args, sanitizeExtraArgs(splitArgs(*preset.ExtraCommand))...)
		}

		args = append(args, outputPath)

		outputPaths = append(outputPaths, outputPath)
		presetIDs = append(presetIDs, d.PresetID)
	}

	return &Job{
		InputPath:   inputPath,
		OutputPaths: outputPaths,
		PresetIDs:   presetIDs,
		Args:        args,
	}, nil
}

// buildVideoFilter 는 -vf 에 넣을 영상 필터 체인을 만든다.
// 회전(transpose)과 화면비 처리(scale/crop/pad)를 조합한다.
// 프리셋에 목표 해상도가 없으면 빈 문자열을 반환한다(필터 미적용).
func buildVideoFilter(p *api.Preset, policy FilterPolicy) string {
	if p.Width <= 0 || p.Height <= 0 {
		return ""
	}

	var filters []string

	// force 모드: transpose 필터로 강제 회전. 값 범위(0~3)를 벗어나면 1로 보정.
	if strings.EqualFold(policy.RotationMode, "force") {
		t := policy.ForceTranspose
		if t < 0 || t > 3 {
			t = 1
		}
		filters = append(filters, fmt.Sprintf("transpose=%d", t))
	}

	// 화면비 처리 방식:
	//   fill    - 화면 가득 채우고 넘치는 부분은 잘라냄(crop)
	//   stretch - 비율 무시하고 목표 해상도로 늘림
	//   기타(fit) - 비율 유지하며 맞추고 남는 여백은 검정 패딩(pad)
	switch strings.ToLower(policy.AspectRatioMode) {
	case "fill":
		filters = append(filters,
			fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase", p.Width, p.Height),
			fmt.Sprintf("crop=%d:%d", p.Width, p.Height),
		)
	case "stretch":
		filters = append(filters, fmt.Sprintf("scale=%d:%d", p.Width, p.Height))
	default:
		filters = append(filters,
			fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease", p.Width, p.Height),
			fmt.Sprintf("pad=%d:%d:(ow-iw)/2:(oh-ih)/2", p.Width, p.Height),
		)
	}

	return strings.Join(filters, ",")
}

// buildVideoCodecArgs 는 영상 코덱 관련 인자(-c:v, 비트레이트/CRF, preset 등)를 만든다.
// GpuYn=="Y" 이면 NVENC 하드웨어 인코더용 인자로 구성한다.
func buildVideoCodecArgs(p *api.Preset) []string {
	gpu := p.GpuYn == "Y"
	codec := mapVideoCodec(p.VideoCodec, gpu)
	args := []string{"-c:v", codec}

	mode := strings.ToLower(p.EncodingType)

	// 인코딩 방식: quality(CRF/CQ 기준) 또는 bitrate(목표 비트레이트 기준).
	switch mode {
	case "quality":
		if p.CrfValue > 0 {
			if gpu {
				args = append(args, "-rc", "vbr", "-cq", fmt.Sprintf("%d", p.CrfValue))
			} else {
				args = append(args, "-crf", fmt.Sprintf("%d", p.CrfValue))
			}
		}
	case "bitrate":
		if p.VideoBitrate != "" {
			if gpu {
				args = append(args, "-rc", "vbr_hq", "-b:v", p.VideoBitrate, "-maxrate", p.VideoBitrate, "-bufsize", doubleBitrate(p.VideoBitrate))
			} else {
				args = append(args, "-b:v", p.VideoBitrate, "-maxrate", p.VideoBitrate, "-bufsize", doubleBitrate(p.VideoBitrate))
			}
		}
	}

	// 인코딩 속도/품질 프리셋. GPU 면 NVENC 프리셋(p1~p7)으로 변환.
	if p.EncodingPreset != "" {
		preset := p.EncodingPreset
		if gpu {
			preset = mapNvencPreset(preset)
		}
		args = append(args, "-preset", preset)
	}
	// profile/level 은 H.264 계열에만 적용(HEVC 는 인자 형식이 달라 생략).
	if p.EncodingProfile != "" && !isHEVC(codec) {
		args = append(args, "-profile:v", p.EncodingProfile)
	}
	if p.EncodingLevel != "" && !isHEVC(codec) {
		args = append(args, "-level:v", p.EncodingLevel)
	}
	// HEVC 는 hvc1 태그를 붙여야 애플 기기 등에서 재생 호환성이 좋다.
	if isHEVC(codec) {
		args = append(args, "-tag:v", "hvc1")
	}

	return args
}

// buildAudioCodecArgs 는 오디오 코덱 인자(-c:a, 비트레이트, 샘플레이트)를 만든다.
// 코덱 미지정 시 aac 기본, "copy" 면 재인코딩 없이 원본 스트림을 복사한다.
func buildAudioCodecArgs(p *api.Preset) []string {
	codec := strings.ToLower(p.AudioCodec)
	if codec == "" {
		codec = "aac"
	}
	args := []string{"-c:a", codec}
	if codec != "copy" {
		if p.AudioBitrate != "" {
			args = append(args, "-b:a", p.AudioBitrate)
		}
		if p.AudioSamplerate > 0 {
			args = append(args, "-ar", fmt.Sprintf("%d", p.AudioSamplerate))
		}
	}
	return args
}

// mapVideoCodec 은 추상 코덱명(h264/h265 등)을 실제 ffmpeg 인코더명으로 변환한다.
// gpu=true 면 NVENC 인코더(h264_nvenc/hevc_nvenc)를 선택한다.
// 매핑에 없는 값은 그대로 ffmpeg 인코더명으로 사용한다.
func mapVideoCodec(codec string, gpu bool) string {
	c := strings.ToLower(strings.TrimSpace(codec))
	switch c {
	case "h264", "avc":
		if gpu {
			return "h264_nvenc"
		}
		return "libx264"
	case "h265", "hevc":
		if gpu {
			return "hevc_nvenc"
		}
		return "libx265"
	case "":
		return "libx264"
	default:
		return c
	}
}

// mapNvencPreset 은 libx264 류 CPU 프리셋명(ultrafast~veryslow)을
// NVENC 프리셋(p1~p7)으로 변환한다. 이미 p1~p7 형식이면 그대로 둔다.
func mapNvencPreset(cpuPreset string) string {
	switch strings.ToLower(strings.TrimSpace(cpuPreset)) {
	case "ultrafast", "superfast", "veryfast":
		return "p1"
	case "faster":
		return "p2"
	case "fast":
		return "p3"
	case "medium", "normal", "":
		return "p4"
	case "slow":
		return "p5"
	case "slower":
		return "p6"
	case "veryslow":
		return "p7"
	default:
		// already in nvenc format like p1-p7
		return cpuPreset
	}
}

// isHEVC 는 인코더명이 HEVC(H.265) 계열인지 판별한다.
func isHEVC(codec string) bool {
	c := strings.ToLower(codec)
	return strings.Contains(c, "x265") || strings.Contains(c, "hevc")
}

// doubleBitrate 는 비트레이트 문자열의 수치를 2배로 만든다(bufsize 계산용).
// 단위 접미사(k, M 등)는 유지한다. 예: "2000k" → "4000k".
func doubleBitrate(b string) string {
	b = strings.TrimSpace(b)
	if b == "" {
		return b
	}
	last := b[len(b)-1]
	if last < '0' || last > '9' {
		num := b[:len(b)-1]
		var n int
		_, err := fmt.Sscanf(num, "%d", &n)
		if err != nil {
			return b
		}
		return fmt.Sprintf("%d%c", n*2, last)
	}
	var n int
	_, err := fmt.Sscanf(b, "%d", &n)
	if err != nil {
		return b
	}
	return fmt.Sprintf("%d", n*2)
}

// blockedExtraFlags: 프리셋 추가 명령어에서 제거할, 값을 갖지 않는 플래그.
// 빌더가 이미 지정하므로 중복/충돌을 막는다.
var blockedExtraFlags = map[string]bool{
	"-y":           true,
	"-n":           true,
	"-hide_banner": true,
	"-nostats":     true,
}

// blockedExtraKeyed: 프리셋 추가 명령어에서 제거할, 뒤에 값 1개를 갖는 옵션.
// 이 옵션과 그 다음 값까지 함께 제거된다.
var blockedExtraKeyed = map[string]bool{
	"-i":        true,
	"-progress": true,
	"-vf":       true,
	"-filter:v": true,
	"-c:v":      true,
	"-c:a":      true,
	"-codec:v":  true,
	"-codec:a":  true,
	"-b:v":      true,
	"-b:a":      true,
	"-f":        true,
	"-loglevel": true,
}

// sanitizeExtraArgs 는 프리셋 추가 명령어 토큰에서 빌더가 관리하는 옵션
// (입력 지정, 코덱, 필터 등)을 걸러낸다. 사용자가 핵심 인자를 덮어써 깨뜨리는 것을 방지한다.
func sanitizeExtraArgs(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	skipNext := false // 직전 토큰이 keyed 옵션이면 그 값도 건너뛴다
	for _, t := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		key := strings.ToLower(t)
		if blockedExtraFlags[key] {
			continue
		}
		if blockedExtraKeyed[key] {
			skipNext = true
			continue
		}
		out = append(out, t)
	}
	return out
}

// splitArgs 는 명령어 문자열을 공백 기준으로 토큰 분리한다.
// 작은따옴표·큰따옴표로 감싼 구간은 공백을 포함해 하나의 토큰으로 묶는다.
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := byte(0)
	for i := range len(s) {
		ch := s[i]
		if inQuote != 0 {
			if ch == inQuote {
				inQuote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			continue
		}
		if ch == ' ' || ch == '\t' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
