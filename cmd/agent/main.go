// Package main 은 트랜스코딩 에이전트의 실행 진입점이다.
//
// 동작 흐름:
//  1. 환경변수에서 설정(config)을 읽고 로거를 초기화한다.
//  2. API 서버에 /init 을 호출해 NATS 큐 접속 정보와 복구 정보를 받는다.
//  3. NATS JetStream consumer 에 연결한다.
//  4. 메인 루프에서 큐 메시지를 1건씩 꺼내 job.Runner 로 처리한다.
//  5. SIGTERM/SIGINT 수신 시 정상 종료한다.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"castware.com/transcoding-agent/internal/api"
	"castware.com/transcoding-agent/internal/config"
	"castware.com/transcoding-agent/internal/ffmpeg"
	"castware.com/transcoding-agent/internal/job"
	"castware.com/transcoding-agent/internal/logging"
	"castware.com/transcoding-agent/internal/queue"
	"castware.com/transcoding-agent/internal/recovery"
)

// main 은 run 을 호출하고, 에러가 발생하면 로그를 남긴 뒤 종료코드 1로 끝낸다.
func main() {
	if err := run(); err != nil {
		slog.Error("agent terminated", "err", err)
		os.Exit(1)
	}
}

// run 은 에이전트의 실제 본체다. 설정 로드 → 초기화 → 메인 루프 순으로 진행하며,
// 정상 종료 시 nil, 치명적 오류 시 에러를 반환한다.
func run() error {
	// 환경변수 기반 설정 로드. 필수값(AGENT_NAME, API_ENDPOINT_URL)이 없으면 에러.
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	logger, logCloser, err := setupLogger(cfg)
	if err != nil {
		return fmt.Errorf("setup logger: %w", err)
	}
	if logCloser != nil {
		defer func() {
			if cerr := logCloser.Close(); cerr != nil {
				fmt.Fprintf(os.Stderr, "log close: %v\n", cerr)
			}
		}()
	}
	slog.SetDefault(logger)
	logger.Info("agent starting",
		"agent", cfg.AgentName,
		"api", cfg.APIEndpointURL,
		"ffmpeg", cfg.FFmpegPath,
		"ffprobe", cfg.FFprobePath,
		"workingInterval", cfg.WorkingReportInterval,
		"stateFile", cfg.StateFile,
		"logFile", cfg.LogFile,
		"logRetentionDays", cfg.LogMaxAgeDays,
		"rotationMode", cfg.RotationMode,
		"aspectRatioMode", cfg.AspectRatioMode,
	)
	defer logger.Info("agent stopped")

	// SIGTERM/SIGINT 수신 시 ctx 가 취소되어 메인 루프와 ffmpeg 실행이 중단된다.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	// 직전 세션에서 처리 중이던 작업 정보(state.json)를 읽어 복구 힌트로 사용한다.
	state := recovery.NewStore(cfg.StateFile)
	prev, err := state.Load()
	if err != nil {
		logger.Warn("load state", "err", err)
	}

	// API 서버에 /init 호출. 이전 작업이 있으면 복구 힌트(entryId/jobId)를 함께 보낸다.
	apiClient := api.NewClient(cfg.APIEndpointURL, cfg.APITimeout, cfg.APIRetryMax, logger)
	initReq := &api.InitRequest{AgentName: cfg.AgentName}
	if prev.LastEntryID != "" && prev.LastJobID != 0 {
		eid := prev.LastEntryID
		jid := prev.LastJobID
		initReq.EntryID = &eid
		initReq.JobID = &jid
		logger.Info("recovery hint", "entryId", eid, "jobId", jid)
	}

	initResp, err := apiClient.Init(ctx, initReq)
	if err != nil {
		return fmt.Errorf("init: %w", err)
	}
	logger.Info("init ok",
		"queueType", initResp.Queue.Type,
		"stream", initResp.Queue.StreamKey,
		"consumer", initResp.Queue.ConsumerName,
	)

	// 서버가 이전 작업을 실패 처리했으면 로그로만 알린다(별도 조치 불필요).
	if initResp.Recovery.UpdatedFail {
		logger.Info("recovery: previous job marked fail by server",
			"entryId", prev.LastEntryID, "jobId", prev.LastJobID)
	}

	// 서버가 큐에 미처리(pending) 메시지가 있다고 알려주면 로그로 남긴다.
	// ours=true 면 그 메시지가 우리가 처리하던 작업이라는 뜻.
	if initResp.Recovery.PendingEntryID != nil || initResp.Recovery.PendingJobID != nil {
		var peid string
		if initResp.Recovery.PendingEntryID != nil {
			peid = *initResp.Recovery.PendingEntryID
		}
		var pjid int64
		if initResp.Recovery.PendingJobID != nil {
			pjid = *initResp.Recovery.PendingJobID
		}
		ours := prev.LastEntryID != "" && peid == prev.LastEntryID
		logger.Info("server reports pending message in queue",
			"pendingEntryId", peid, "pendingJobId", pjid, "ours", ours)
	}

	// init 으로 복구 보고를 마쳤으므로 이전 상태 파일을 비운다.
	if prev.LastEntryID != "" || prev.LastJobID != 0 {
		if cerr := state.Clear(); cerr != nil {
			logger.Warn("clear state after init", "err", cerr)
		}
	}

	// 이 에이전트는 NATS 큐만 지원한다.
	if initResp.Queue.Type != "nats" {
		return fmt.Errorf("unsupported queue type %q (this agent supports only nats)", initResp.Queue.Type)
	}

	// NATS 서버 주소 결정: natsServers 배열 우선, 없으면 host:port 로 조합.
	natsServers := initResp.Queue.NatsServers
	if len(natsServers) == 0 {
		if initResp.Queue.Host != "" && initResp.Queue.Port != 0 {
			natsServers = []string{fmt.Sprintf("nats://%s:%d", initResp.Queue.Host, initResp.Queue.Port)}
		} else {
			return fmt.Errorf("no nats servers in init response")
		}
	}

	// consumer 이름 결정: consumerGroup 우선, 없으면 consumerName 사용.
	consumerName := initResp.Queue.ConsumerGroup
	if consumerName == "" {
		consumerName = initResp.Queue.ConsumerName
	}
	if consumerName == "" {
		return fmt.Errorf("no consumer name in init response")
	}

	// NATS JetStream consumer 에 연결한다.
	consumer, err := queue.NewNATSConsumer(ctx, queue.NATSConfig{
		Servers:      natsServers,
		StreamName:   initResp.Queue.StreamKey,
		ConsumerName: consumerName,
	}, logger)
	if err != nil {
		return fmt.Errorf("nats consumer: %w", err)
	}
	defer consumer.Close()

	// ffmpeg 실행기와 작업 처리기(job.Runner)를 구성한다.
	ffmpegRunner := ffmpeg.NewRunner(cfg.FFmpegPath, logger)
	jobRunner := job.NewRunner(job.Config{
		APIClient:       apiClient,
		FFmpeg:          ffmpegRunner,
		FFprobePath:     cfg.FFprobePath,
		WorkingInterval: cfg.WorkingReportInterval,
		Policy: ffmpeg.FilterPolicy{
			RotationMode:    cfg.RotationMode,
			ForceTranspose:  cfg.RotationForceTranspose,
			AspectRatioMode: cfg.AspectRatioMode,
		},
		State:   state,
		AgentID: cfg.AgentName,
		Logger:  logger,
	})

	// 메인 루프: 종료 신호 전까지 큐에서 메시지를 꺼내 처리한다.
	logger.Info("entering main loop")
	for {
		// 종료 신호를 받았으면 루프 탈출.
		if err := ctx.Err(); err != nil {
			logger.Info("shutdown signal received")
			return nil
		}

		// 최대 5초 대기하며 메시지 1건을 가져온다.
		msg, err := consumer.Next(ctx, 5*time.Second)
		if err != nil {
			// 종료 중이면 조용히 끝낸다.
			if ctx.Err() != nil {
				return nil
			}
			// 일시적 오류는 2초 쉬고 재시도한다.
			logger.Error("consume error", "err", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
			continue
		}
		// 대기시간 안에 메시지가 없으면 msg==nil. 다시 루프.
		if msg == nil {
			continue
		}
		// 메시지 1건을 동기 처리한다(처리 완료까지 다음 메시지를 가져오지 않음).
		jobRunner.Process(ctx, msg)
	}
}

// setupLogger 는 설정에 따라 JSON 형식 slog 로거를 만든다.
// 항상 stdout 으로 출력하며, LogFile 이 지정되면 일자별 회전 파일에도 함께 기록한다.
// 두 번째 반환값(io.Closer)은 파일 로거를 닫기 위한 핸들이며, 파일 미사용 시 nil 이다.
func setupLogger(cfg *config.Config) (*slog.Logger, io.Closer, error) {
	// 문자열 로그 레벨을 slog.Level 로 변환. 알 수 없는 값은 info.
	var lvl slog.Level
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}

	writers := []io.Writer{os.Stdout}
	var closer io.Closer
	if cfg.LogFile != "" {
		rotator := logging.NewDailyRotator(cfg.LogFile, cfg.LogMaxAgeDays, func(err error) {
			fmt.Fprintf(os.Stderr, "log rotator error: %v\n", err)
		})
		// 빈 쓰기로 파일 생성 가능 여부를 미리 확인한다(실패 시 즉시 에러).
		if _, err := rotator.Write(nil); err != nil {
			return nil, nil, fmt.Errorf("open log file %s: %w", cfg.LogFile, err)
		}
		writers = append(writers, rotator)
		closer = rotator
	}

	// stdout 과 파일에 동시에 기록하는 멀티라이터로 JSON 핸들러를 만든다.
	out := io.MultiWriter(writers...)
	h := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: lvl})
	return slog.New(h), closer, nil
}
