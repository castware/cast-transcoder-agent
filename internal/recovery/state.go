// Package recovery 는 처리 중이던 작업 정보를 파일에 저장해,
// 에이전트가 비정상 종료 후 재기동될 때 복구할 수 있게 한다.
package recovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// State 는 마지막으로 처리 중이던 작업의 식별 정보다.
type State struct {
	LastEntryID string `json:"lastEntryId,omitempty"` // 마지막 메시지 entryId
	LastJobID   int64  `json:"lastJobId,omitempty"`   // 마지막 작업 jobId
}

// Store 는 State 를 JSON 파일로 읽고 쓰는 저장소다(동시 접근 안전).
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore 는 지정 경로의 상태 파일을 다루는 Store 를 만든다.
func NewStore(path string) *Store {
	return &Store{path: path}
}

// Load 는 상태 파일을 읽는다. 파일이 없거나 비어 있으면 빈 State 를 반환한다.
func (s *Store) Load() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return State{}, nil
		}
		return State{}, fmt.Errorf("read state: %w", err)
	}
	if len(data) == 0 {
		return State{}, nil
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("decode state: %w", err)
	}
	return st, nil
}

// Save 는 State 를 파일에 기록한다.
// 임시 파일에 쓰고 fsync 후 rename 하는 원자적 쓰기로, 쓰는 도중 크래시해도 파일이 깨지지 않는다.
func (s *Store) Save(st State) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir state dir: %w", err)
	}

	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}

	// 같은 디렉터리에 임시 파일을 만든다(rename 이 원자적이려면 동일 파일시스템이어야 함).
	tmp, err := os.CreateTemp(dir, "state-*.tmp")
	if err != nil {
		return fmt.Errorf("create tmp: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write tmp: %w", err)
	}
	// 디스크에 확실히 반영(fsync)한 뒤 닫고, 원래 경로로 원자적 교체.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("sync tmp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("close tmp: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("rename tmp: %w", err)
	}
	return nil
}

// Clear 는 상태를 비운다(빈 State 를 저장). 작업 완료·복구 보고 후 호출한다.
func (s *Store) Clear() error {
	return s.Save(State{})
}
