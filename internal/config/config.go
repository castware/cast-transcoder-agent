// Package config 는 환경변수에서 에이전트 설정을 읽어들인다.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Config 는 에이전트 실행에 필요한 모든 설정값을 담는다.
type Config struct {
	AgentName              string        // 에이전트 식별 이름 (필수, AGENT_NAME)
	APIEndpointURL         string        // API 서버 기본 URL (필수, API_ENDPOINT_URL)
	APITimeout             time.Duration // API 호출 타임아웃 (API_TIMEOUT_SEC, 기본 10초)
	APIRetryMax            int           // API 호출 최대 재시도 횟수 (API_RETRY_MAX, 기본 3)
	FFmpegPath             string        // ffmpeg 실행파일 경로 (FFMPEG_PATH)
	FFprobePath            string        // ffprobe 실행파일 경로 (FFPROBE_PATH)
	WorkingReportInterval  time.Duration // 진행률 보고 최소 간격 (WORKING_REPORT_INTERVAL_SEC, 기본 5초, 하한 2초)
	StateFile              string        // 복구용 상태 파일 경로 (STATE_FILE)
	LogLevel               string        // 로그 레벨: debug|info|warn|error (LOG_LEVEL)
	LogFile                string        // 로그 파일 경로 (LOG_FILE, 빈 값이면 파일 미기록)
	LogMaxAgeDays          int           // 로그 파일 보관 일수 (LOG_MAX_AGE_DAYS, 기본 30)
	RotationMode           string        // 회전 처리 모드: auto|ignore|force (ROTATION_MODE)
	AspectRatioMode        string        // 화면비 처리 모드: fit|fill|stretch (ASPECT_RATIO_MODE)
	RotationForceTranspose int           // force 모드일 때 transpose 값 0~3 (ROTATION_FORCE_TRANSPOSE)
}

// Load 는 환경변수를 읽어 Config 를 만든다.
// 필수값(AGENT_NAME, API_ENDPOINT_URL)이 없으면 에러를 반환한다.
func Load() (*Config, error) {
	c := &Config{
		AgentName:              os.Getenv("AGENT_NAME"),
		APIEndpointURL:         os.Getenv("API_ENDPOINT_URL"),
		APITimeout:             getDuration("API_TIMEOUT_SEC", 10*time.Second),
		APIRetryMax:            getInt("API_RETRY_MAX", 3),
		FFmpegPath:             os.Getenv("FFMPEG_PATH"),
		FFprobePath:            os.Getenv("FFPROBE_PATH"),
		WorkingReportInterval:  getDuration("WORKING_REPORT_INTERVAL_SEC", 5*time.Second),
		StateFile:              getStringDefault("STATE_FILE", "/var/lib/transcoding-agent/state.json"),
		LogLevel:               getStringDefault("LOG_LEVEL", "info"),
		LogFile:                getStringDefault("LOG_FILE", "/var/log/transcoding-agent/agent.log"),
		LogMaxAgeDays:          getInt("LOG_MAX_AGE_DAYS", 30),
		RotationMode:           getStringDefault("ROTATION_MODE", "auto"),
		AspectRatioMode:        getStringDefault("ASPECT_RATIO_MODE", "fit"),
		RotationForceTranspose: getInt("ROTATION_FORCE_TRANSPOSE", 1),
	}

	if c.AgentName == "" {
		return nil, errors.New("AGENT_NAME is required")
	}
	if c.APIEndpointURL == "" {
		return nil, errors.New("API_ENDPOINT_URL is required (e.g. http://api.example.com/api/agent)")
	}

	// 진행률 보고가 너무 잦으면 API 부하가 커지므로 하한을 2초로 강제한다.
	if c.WorkingReportInterval < 2*time.Second {
		c.WorkingReportInterval = 2 * time.Second
	}

	// ffmpeg/ffprobe 경로가 지정되지 않으면 실행파일과 같은 디렉터리에 있다고 가정한다.
	if c.FFmpegPath == "" || c.FFprobePath == "" {
		exePath, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable path: %w", err)
		}
		exeDir := filepath.Dir(exePath)
		if c.FFmpegPath == "" {
			c.FFmpegPath = filepath.Join(exeDir, "ffmpeg")
		}
		if c.FFprobePath == "" {
			c.FFprobePath = filepath.Join(exeDir, "ffprobe")
		}
	}

	return c, nil
}

// getStringDefault 는 환경변수 값을 읽되, 비어 있으면 기본값 def 를 반환한다.
func getStringDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// getInt 는 환경변수를 정수로 파싱한다. 미설정·파싱 실패 시 기본값 def 를 반환한다.
func getInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// getDuration 은 환경변수를 "초 단위 정수"로 읽어 time.Duration 으로 변환한다.
// 미설정·파싱 실패 시 기본값 def 를 반환한다.
func getDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return time.Duration(n) * time.Second
}
