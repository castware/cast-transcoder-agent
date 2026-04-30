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

type NATSConfig struct {
	Servers      []string
	StreamName   string
	ConsumerName string
}

type natsMessage struct {
	jobID   int64
	entryID string
	raw     jetstream.Msg
}

func (m *natsMessage) JobID() int64    { return m.jobID }
func (m *natsMessage) EntryID() string { return m.entryID }
func (m *natsMessage) Ack() error      { return m.raw.Ack() }
func (m *natsMessage) Nak() error      { return m.raw.Nak() }
func (m *natsMessage) Term() error     { return m.raw.Term() }

type natsConsumer struct {
	nc       *nats.Conn
	consumer jetstream.Consumer
	logger   *slog.Logger
}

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

func (c *natsConsumer) Next(ctx context.Context, wait time.Duration) (Message, error) {
	batch, err := c.consumer.Fetch(1, jetstream.FetchMaxWait(wait))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nats.ErrTimeout) {
			return nil, nil
		}
		return nil, fmt.Errorf("fetch: %w", err)
	}

	for raw := range batch.Messages() {
		msg, perr := parseMessage(raw, c.logger)
		if perr != nil {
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

func (c *natsConsumer) Close() error {
	if c.nc != nil {
		c.logger.Info("nats consumer closing")
		c.nc.Close()
	}
	return nil
}

func parseMessage(raw jetstream.Msg, logger *slog.Logger) (*natsMessage, error) {
	md, err := raw.Metadata()
	if err != nil {
		return nil, fmt.Errorf("metadata: %w", err)
	}

	var payload struct {
		JobID int64 `json:"jobId"`
	}
	data := raw.Data()
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("decode payload: %w (data=%q)", err, util.Truncate(string(data), 256))
	}
	if payload.JobID == 0 {
		return nil, fmt.Errorf("missing or zero jobId in payload (data=%q)", util.Truncate(string(data), 256))
	}

	entryID := strconv.FormatUint(md.Sequence.Stream, 10)
	logger.Info("message received",
		"jobId", payload.JobID,
		"entryId", entryID,
		"subject", raw.Subject(),
		"deliveries", md.NumDelivered,
	)
	return &natsMessage{
		jobID:   payload.JobID,
		entryID: entryID,
		raw:     raw,
	}, nil
}

