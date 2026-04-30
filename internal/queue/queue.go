package queue

import (
	"context"
	"time"
)

type Message interface {
	JobID() int64
	EntryID() string
	Ack() error
	Nak() error
	Term() error
}

type Consumer interface {
	Next(ctx context.Context, wait time.Duration) (Message, error)
	Close() error
}
