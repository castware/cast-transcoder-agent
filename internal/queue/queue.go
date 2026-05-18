// Package queue 는 작업 메시지 큐의 추상 인터페이스와 NATS 구현을 제공한다.
package queue

import (
	"context"
	"time"
)

// Message 는 큐에서 받은 작업 메시지 1건이다.
// 처리 후 반드시 Ack/Nak/Term 중 하나로 응답해야 한다.
type Message interface {
	JobID() int64    // 작업 ID
	EntryID() string // 메시지 식별자(NATS 에선 stream sequence)
	Ack() error      // 처리 성공 — 큐에서 제거
	Nak() error      // 처리 실패 — 재전달 요청
	Term() error     // 영구 폐기 — 재전달하지 않음
}

// Consumer 는 큐에서 메시지를 꺼내는 소비자다.
type Consumer interface {
	// Next 는 메시지 1건을 가져온다. wait 시간 내에 없으면 (nil, nil) 을 반환한다.
	Next(ctx context.Context, wait time.Duration) (Message, error)
	Close() error
}
