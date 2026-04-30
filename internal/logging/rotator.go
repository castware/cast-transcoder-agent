package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const dateLayout = "2006-01-02"

// DailyRotator is an io.Writer that writes to a date-stamped file
// (e.g. "agent.2026-04-29.log") and rolls over at local midnight.
// Files older than MaxAge days are deleted on each rollover.
type DailyRotator struct {
	dir     string
	base    string
	ext     string
	maxAge  time.Duration
	onError func(error)

	mu       sync.Mutex
	file     *os.File
	fileDate string
}

// NewDailyRotator creates a rotator for the given canonical filename
// (e.g. "/var/log/transcoding-agent/agent.log"). Date is interpolated
// before the extension: "/var/log/transcoding-agent/agent.YYYY-MM-DD.log".
// Pass maxAgeDays<=0 to keep all history.
func NewDailyRotator(filename string, maxAgeDays int, onError func(error)) *DailyRotator {
	dir := filepath.Dir(filename)
	name := filepath.Base(filename)
	ext := filepath.Ext(name)
	if ext == "" {
		ext = ".log"
	}
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		base = "agent"
	}
	return &DailyRotator{
		dir:     dir,
		base:    base,
		ext:     ext,
		maxAge:  time.Duration(maxAgeDays) * 24 * time.Hour,
		onError: onError,
	}
}

// Write satisfies io.Writer. On a date change it closes the current file,
// opens the new day's file, and triggers async cleanup of expired files.
func (r *DailyRotator) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	today := time.Now().Format(dateLayout)
	if r.file == nil || r.fileDate != today {
		if err := r.rotateLocked(today); err != nil {
			return 0, err
		}
	}
	return r.file.Write(p)
}

func (r *DailyRotator) rotateLocked(today string) error {
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return fmt.Errorf("mkdir log dir %s: %w", r.dir, err)
	}
	path := filepath.Join(r.dir, fmt.Sprintf("%s.%s%s", r.base, today, r.ext))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open log file %s: %w", path, err)
	}
	r.file = f
	r.fileDate = today

	linkPath := filepath.Join(r.dir, r.base+r.ext)
	_ = os.Remove(linkPath)
	if err := os.Symlink(filepath.Base(path), linkPath); err != nil {
		r.report(fmt.Errorf("symlink %s -> %s: %w", linkPath, path, err))
	}

	if r.maxAge > 0 {
		go r.cleanup()
	}
	return nil
}

func (r *DailyRotator) cleanup() {
	cutoff := time.Now().Add(-r.maxAge)
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		r.report(fmt.Errorf("read log dir %s: %w", r.dir, err))
		return
	}
	prefix := r.base + "."
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, r.ext) {
			continue
		}
		dateStr := strings.TrimSuffix(strings.TrimPrefix(name, prefix), r.ext)
		t, err := time.Parse(dateLayout, dateStr)
		if err != nil {
			continue
		}
		if t.Before(cutoff) {
			path := filepath.Join(r.dir, name)
			if err := os.Remove(path); err != nil {
				r.report(fmt.Errorf("remove expired log %s: %w", path, err))
			}
		}
	}
}

// Close releases the underlying file. Safe to call multiple times.
func (r *DailyRotator) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file != nil {
		err := r.file.Close()
		r.file = nil
		return err
	}
	return nil
}

func (r *DailyRotator) report(err error) {
	if r.onError != nil {
		r.onError(err)
	}
}
