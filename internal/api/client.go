package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"castware.com/transcoding-agent/internal/util"
)

// Client 는 트랜스코딩 API 서버에 대한 HTTP 클라이언트다.
// 5xx 응답과 네트워크 오류에 대해 지수적 backoff 재시도를 수행한다.
type Client struct {
	baseURL    string       // API 기본 URL (끝 슬래시 제거됨)
	httpClient *http.Client // 타임아웃이 설정된 HTTP 클라이언트
	retryMax   int          // 최대 재시도 횟수
	logger     *slog.Logger
}

// NewClient 는 Client 를 생성한다. baseURL 끝의 슬래시는 제거된다.
func NewClient(baseURL string, timeout time.Duration, retryMax int, logger *slog.Logger) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: timeout},
		retryMax:   retryMax,
		logger:     logger,
	}
}

// Init 는 POST /init 을 호출해 큐 접속 정보와 복구 정보를 받는다.
// 응답 코드가 "00" 이 아니면 응답과 함께 에러를 반환한다.
func (c *Client) Init(ctx context.Context, req *InitRequest) (*InitResponse, error) {
	var resp InitResponse
	if err := c.do(ctx, http.MethodPost, "/init", req, &resp); err != nil {
		return nil, err
	}
	if resp.Code != "00" {
		return &resp, fmt.Errorf("init failed: code=%s message=%s", resp.Code, resp.Message)
	}
	return &resp, nil
}

// GetJob 은 GET /jobs/{jobID} 를 호출해 작업 상세 정보를 받는다.
func (c *Client) GetJob(ctx context.Context, jobID int64) (*JobResponse, error) {
	var resp JobResponse
	path := "/jobs/" + strconv.FormatInt(jobID, 10)
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	if resp.Code != "00" {
		return &resp, fmt.Errorf("getJob failed: code=%s message=%s", resp.Code, resp.Message)
	}
	return &resp, nil
}

// Update 는 POST /jobs/{jobID}/update 를 호출해 작업 진행 상황을 보고한다.
// start/working/success/fail 모드 보고에 공통으로 쓰인다.
func (c *Client) Update(ctx context.Context, jobID int64, req *UpdateRequest) (*UpdateResponse, error) {
	var resp UpdateResponse
	path := "/jobs/" + strconv.FormatInt(jobID, 10) + "/update"
	if err := c.do(ctx, http.MethodPost, path, req, &resp); err != nil {
		return nil, err
	}
	if resp.Code != "00" {
		return &resp, fmt.Errorf("update failed: code=%s message=%s", resp.Code, resp.Message)
	}
	return &resp, nil
}

// do 는 JSON 요청/응답 HTTP 호출의 공통 구현이다.
// reqBody 를 JSON 으로 인코딩해 전송하고, 응답을 respBody 로 디코딩한다.
// 네트워크 오류와 5xx 응답은 backoff 후 재시도하며, 4xx 는 즉시 에러로 반환한다.
func (c *Client) do(ctx context.Context, method, path string, reqBody, respBody any) error {
	url := c.baseURL + path

	// 요청 본문을 미리 한 번만 직렬화한다(재시도 시 재사용).
	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
	}

	// 재시도 간 대기 시간. 재시도 횟수가 backoffs 길이를 넘으면 마지막 값(1초)을 유지한다.
	backoffs := []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	var lastErr error

	for attempt := 0; attempt <= c.retryMax; attempt++ {
		// 두 번째 시도부터는 backoff 만큼 대기한다.
		if attempt > 0 {
			delay := backoffs[min(attempt-1, len(backoffs)-1)]
			c.logger.Warn("api retry", "method", method, "url", url, "attempt", attempt, "delay", delay, "lastErr", lastErr)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}

		var body io.Reader
		if bodyBytes != nil {
			body = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, body)
		if err != nil {
			return fmt.Errorf("build request: %w", err)
		}
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept", "application/json")

		// 네트워크 오류는 재시도 대상.
		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		respData, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("read response: %w", readErr)
			// 본문 읽기 실패라도 5xx 면 재시도, 그 외엔 즉시 반환.
			if resp.StatusCode >= 500 {
				continue
			}
			return lastErr
		}

		// 5xx 서버 오류는 재시도 대상.
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("server error: status=%d body=%s", resp.StatusCode, util.Truncate(string(respData), 256))
			continue
		}

		// 응답 본문을 디코딩한다(4xx 라도 에러 코드를 읽을 수 있도록 먼저 수행).
		if respBody != nil && len(respData) > 0 {
			if err := json.Unmarshal(respData, respBody); err != nil {
				return fmt.Errorf("decode response (status=%d): %w body=%s", resp.StatusCode, err, util.Truncate(string(respData), 256))
			}
		}

		// 4xx 클라이언트 오류는 재시도해도 무의미하므로 즉시 반환.
		if resp.StatusCode >= 400 {
			return fmt.Errorf("client error: status=%d body=%s", resp.StatusCode, util.Truncate(string(respData), 256))
		}

		return nil
	}

	// 재시도를 모두 소진한 경우.
	if lastErr == nil {
		lastErr = errors.New("retry exhausted with no error captured")
	}
	return fmt.Errorf("api %s %s failed after %d attempts: %w", method, path, c.retryMax+1, lastErr)
}
