package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"castware.com/transcoding-agent/internal/util"
)

// NATSConfig 는 NATS JetStream consumer 접속 설정이다.
type NATSConfig struct {
	Servers      []string // NATS 서버 URL 목록
	StreamName   string   // JetStream 스트림 이름
	ConsumerName string   // consumer 이름
}

// natsMessage 는 queue.Message 의 NATS JetStream 구현이다.
type natsMessage struct {
	jobID   int64
	entryID string
	raw     jetstream.Msg // 원본 JetStream 메시지
}

func (m *natsMessage) JobID() int64    { return m.jobID }
func (m *natsMessage) EntryID() string { return m.entryID }
func (m *natsMessage) Ack() error      { return m.raw.Ack() }
func (m *natsMessage) Nak() error      { return m.raw.Nak() }
func (m *natsMessage) Term() error     { return m.raw.Term() }

// natsConsumer 는 queue.Consumer 의 NATS JetStream 구현이다.
type natsConsumer struct {
	nc       *nats.Conn
	consumer jetstream.Consumer
	logger   *slog.Logger
}

// NewNATSConsumer 는 NATS 에 연결하고 기존 JetStream consumer 에 바인딩한다.
// 연결은 무한 재시도(MaxReconnects=-1)하도록 설정된다.
func NewNATSConsumer(ctx context.Context, cfg NATSConfig, logger *slog.Logger) (Consumer, error) {
	if len(cfg.Servers) == 0 {
		return nil, errors.New("nats servers required")
	}
	if cfg.StreamName == "" {
		return nil, errors.New("stream name required")
	}
	if cfg.ConsumerName == "" {
		return nil, errors.New("consumer name required")
	}

	// 무한 재연결: 끊겨도 계속 재접속을 시도한다.
	nc, err := nats.Connect(
		strings.Join(cfg.Servers, ","),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
		nats.RetryOnFailedConnect(true),
		nats.Name("transcoding-agent"),
	)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream context: %w", err)
	}

	consCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cons, err := js.Consumer(consCtx, cfg.StreamName, cfg.ConsumerName)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("bind consumer %q on stream %q: %w", cfg.ConsumerName, cfg.StreamName, err)
	}

	logger.Info("nats consumer connected",
		"servers", cfg.Servers,
		"stream", cfg.StreamName,
		"consumer", cfg.ConsumerName,
	)
	return &natsConsumer{nc: nc, consumer: cons, logger: logger}, nil
}

// Next 는 메시지를 최대 1건 가져온다. wait 시간 내에 메시지가 없으면 (nil, nil).
// 형식이 잘못된 메시지는 Term 으로 폐기하고 다음 메시지를 시도한다.
func (c *natsConsumer) Next(ctx context.Context, wait time.Duration) (Message, error) {
	batch, err := c.consumer.Fetch(1, jetstream.FetchMaxWait(wait))
	if err != nil {
		// 대기 시간 초과는 정상(메시지 없음)으로 처리.
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nats.ErrTimeout) {
			return nil, nil
		}
		return nil, fmt.Errorf("fetch: %w", err)
	}

	for raw := range batch.Messages() {
		msg, perr := parseMessage(raw, c.logger)
		if perr != nil {
			// 파싱 불가 메시지는 재전달해도 무의미하므로 영구 폐기.
			c.logger.Error("malformed message terminated", "err", perr)
			_ = raw.Term()
			continue
		}
		return msg, nil
	}

	if berr := batch.Error(); berr != nil {
		return nil, fmt.Errorf("fetch batch: %w", berr)
	}
	return nil, nil
}

// Close 는 NATS 연결을 닫는다.
func (c *natsConsumer) Close() error {
	if c.nc != nil {
		c.logger.Info("nats consumer closing")
		c.nc.Close()
	}
	return nil
}

// parseMessage 는 JetStream 원본 메시지에서 jobId 와 entryId 를 뽑아 natsMessage 로 만든다.
// entryId 는 메시지의 stream sequence 를 사용한다.
func parseMessage(raw jetstream.Msg, logger *slog.Logger) (*natsMessage, error) {
	md, err := raw.Metadata()
	if err != nil {
		return nil, fmt.Errorf("metadata: %w", err)
	}

	// 페이로드에서 jobId 만 추출한다(나머지 정보는 API GetJob 으로 받음).
	var payload struct {
		JobID flexInt64 `json:"jobId"`
	}
	data := raw.Data()
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("decode payload: %w (data=%q)", err, util.Truncate(string(data), 256))
	}
	if int64(payload.JobID) == 0 {
		return nil, fmt.Errorf("missing or zero jobId in payload (data=%q)", util.Truncate(string(data), 256))
	}

	// stream sequence 를 문자열 entryId 로 사용한다.
	entryID := strconv.FormatUint(md.Sequence.Stream, 10)
	logger.Info("message received",
		"jobId", int64(payload.JobID),
		"entryId", entryID,
		"subject", raw.Subject(),
		"deliveries", md.NumDelivered,
	)
	return &natsMessage{
		jobID:   int64(payload.JobID),
		entryID: entryID,
		raw:     raw,
	}, nil
}

// flexInt64 accepts both JSON number (3) and JSON string ("3") for int64 fields.
// Cast Transcoder publisher 가 jobId 를 문자열로 발행하는 경우가 있어 lenient parse 적용.
type flexInt64 int64

// UnmarshalJSON 은 숫자/문자열/null 어느 형태든 int64 로 파싱한다.
func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		return nil
	}
	// strip surrounding quotes if present
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if s == "" {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("flexInt64: cannot parse %q: %w", s, err)
	}
	*f = flexInt64(n)
	return nil
}
