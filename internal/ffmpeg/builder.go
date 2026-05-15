package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"

	"castware.com/transcoding-agent/internal/api"
)

type OutputSpec struct {
	Detail *api.JobDetail
	Item   *api.ProfileItem
}

type Job struct {
	InputPath   string
	OutputPaths []string
	PresetIDs   []int64
	Args        []string
}

type FilterPolicy struct {
	RotationMode    string
	ForceTranspose  int
	AspectRatioMode string
}

type BuildOptions struct {
	Policy FilterPolicy
}

func BuildJob(job *api.Job, outputs []OutputSpec, opts BuildOptions) (*Job, error) {
	if len(outputs) == 0 {
		return nil, fmt.Errorf("no outputs")
	}

	inputPath := filepath.Join(job.SourceBasePath, job.SourceSubPath, job.SourceFileName)
	if inputPath == "" {
		return nil, fmt.Errorf("input path empty")
	}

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

	for _, o := range outputs {
		d := o.Detail
		item := o.Item
		if d == nil || item == nil {
			return nil, fmt.Errorf("output spec has nil detail or item")
		}
		outputPath := filepath.Join(d.VideoBasePath, d.VideoSubPath, d.VideoFilename)
		if outputPath == "" {
			return nil, fmt.Errorf("output path empty")
		}

		preset := &item.Preset

		itemPolicy := opts.Policy
		if m := strings.TrimSpace(item.RotationMode); m != "" {
			itemPolicy.RotationMode = m
		}
		if m := strings.TrimSpace(item.AspectRatioMode); m != "" {
			itemPolicy.AspectRatioMode = m
		}

		if vf := buildVideoFilter(preset, itemPolicy); vf != "" {
			args = append(args, "-vf", vf)
		}

		args = append(args, buildVideoCodecArgs(preset)...)
		args = append(args, buildAudioCodecArgs(preset)...)

		if preset.Format != "" {
			args = append(args, "-f", preset.Format)
		}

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

func buildVideoFilter(p *api.Preset, policy FilterPolicy) string {
	if p.Width <= 0 || p.Height <= 0 {
		return ""
	}

	var filters []string

	if strings.EqualFold(policy.RotationMode, "force") {
		t := policy.ForceTranspose
		if t < 0 || t > 3 {
			t = 1
		}
		filters = append(filters, fmt.Sprintf("transpose=%d", t))
	}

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

func buildVideoCodecArgs(p *api.Preset) []string {
	gpu := p.GpuYn == "Y"
	codec := mapVideoCodec(p.VideoCodec, gpu)
	args := []string{"-c:v", codec}

	mode := strings.ToLower(p.EncodingType)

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

	if p.EncodingPreset != "" {
		preset := p.EncodingPreset
		if gpu {
			preset = mapNvencPreset(preset)
		}
		args = append(args, "-preset", preset)
	}
	if p.EncodingProfile != "" && !isHEVC(codec) {
		args = append(args, "-profile:v", p.EncodingProfile)
	}
	if p.EncodingLevel != "" && !isHEVC(codec) {
		args = append(args, "-level:v", p.EncodingLevel)
	}
	if isHEVC(codec) {
		args = append(args, "-tag:v", "hvc1")
	}

	return args
}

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

func isHEVC(codec string) bool {
	c := strings.ToLower(codec)
	return strings.Contains(c, "x265") || strings.Contains(c, "hevc")
}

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

// flag-only options (no following value)
var blockedExtraFlags = map[string]bool{
	"-y":           true,
	"-n":           true,
	"-hide_banner": true,
	"-nostats":     true,
}

// options that consume one following value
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

func sanitizeExtraArgs(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	skipNext := false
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
