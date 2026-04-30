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

func main() {
	if err := run(); err != nil {
		slog.Error("agent terminated", "err", err)
		os.Exit(1)
	}
}

func run() error {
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	state := recovery.NewStore(cfg.StateFile)
	prev, err := state.Load()
	if err != nil {
		logger.Warn("load state", "err", err)
	}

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

	if initResp.Recovery.UpdatedFail {
		logger.Info("recovery: previous job marked fail by server",
			"entryId", prev.LastEntryID, "jobId", prev.LastJobID)
	}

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

	if prev.LastEntryID != "" || prev.LastJobID != 0 {
		if cerr := state.Clear(); cerr != nil {
			logger.Warn("clear state after init", "err", cerr)
		}
	}

	if initResp.Queue.Type != "nats" {
		return fmt.Errorf("unsupported queue type %q (this agent supports only nats)", initResp.Queue.Type)
	}

	natsServers := initResp.Queue.NatsServers
	if len(natsServers) == 0 {
		if initResp.Queue.Host != "" && initResp.Queue.Port != 0 {
			natsServers = []string{fmt.Sprintf("nats://%s:%d", initResp.Queue.Host, initResp.Queue.Port)}
		} else {
			return fmt.Errorf("no nats servers in init response")
		}
	}

	consumerName := initResp.Queue.ConsumerGroup
	if consumerName == "" {
		consumerName = initResp.Queue.ConsumerName
	}
	if consumerName == "" {
		return fmt.Errorf("no consumer name in init response")
	}

	consumer, err := queue.NewNATSConsumer(ctx, queue.NATSConfig{
		Servers:      natsServers,
		StreamName:   initResp.Queue.StreamKey,
		ConsumerName: consumerName,
	}, logger)
	if err != nil {
		return fmt.Errorf("nats consumer: %w", err)
	}
	defer consumer.Close()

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

	logger.Info("entering main loop")
	for {
		if err := ctx.Err(); err != nil {
			logger.Info("shutdown signal received")
			return nil
		}

		msg, err := consumer.Next(ctx, 5*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			logger.Error("consume error", "err", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if msg == nil {
			continue
		}
		jobRunner.Process(ctx, msg)
	}
}

func setupLogger(cfg *config.Config) (*slog.Logger, io.Closer, error) {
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
		if _, err := rotator.Write(nil); err != nil {
			return nil, nil, fmt.Errorf("open log file %s: %w", cfg.LogFile, err)
		}
		writers = append(writers, rotator)
		closer = rotator
	}

	out := io.MultiWriter(writers...)
	h := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: lvl})
	return slog.New(h), closer, nil
}
