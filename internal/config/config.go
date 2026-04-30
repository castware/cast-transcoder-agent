package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type Config struct {
	AgentName              string
	APIEndpointURL         string
	APITimeout             time.Duration
	APIRetryMax            int
	FFmpegPath             string
	FFprobePath            string
	WorkingReportInterval  time.Duration
	StateFile              string
	LogLevel               string
	LogFile                string
	LogMaxAgeDays          int
	RotationMode           string
	AspectRatioMode        string
	RotationForceTranspose int
}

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

	if c.WorkingReportInterval < 2*time.Second {
		c.WorkingReportInterval = 2 * time.Second
	}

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

func getStringDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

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
