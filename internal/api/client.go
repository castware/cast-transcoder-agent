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

type Client struct {
	baseURL    string
	httpClient *http.Client
	retryMax   int
	logger     *slog.Logger
}

func NewClient(baseURL string, timeout time.Duration, retryMax int, logger *slog.Logger) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: timeout},
		retryMax:   retryMax,
		logger:     logger,
	}
}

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

func (c *Client) do(ctx context.Context, method, path string, reqBody, respBody any) error {
	url := c.baseURL + path

	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
	}

	backoffs := []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	var lastErr error

	for attempt := 0; attempt <= c.retryMax; attempt++ {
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

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		respData, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("read response: %w", readErr)
			if resp.StatusCode >= 500 {
				continue
			}
			return lastErr
		}

		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("server error: status=%d body=%s", resp.StatusCode, util.Truncate(string(respData), 256))
			continue
		}

		if respBody != nil && len(respData) > 0 {
			if err := json.Unmarshal(respData, respBody); err != nil {
				return fmt.Errorf("decode response (status=%d): %w body=%s", resp.StatusCode, err, util.Truncate(string(respData), 256))
			}
		}

		if resp.StatusCode >= 400 {
			return fmt.Errorf("client error: status=%d body=%s", resp.StatusCode, util.Truncate(string(respData), 256))
		}

		return nil
	}

	if lastErr == nil {
		lastErr = errors.New("retry exhausted with no error captured")
	}
	return fmt.Errorf("api %s %s failed after %d attempts: %w", method, path, c.retryMax+1, lastErr)
}

