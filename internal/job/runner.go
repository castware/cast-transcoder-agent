package job

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"castware.com/transcoding-agent/internal/api"
	"castware.com/transcoding-agent/internal/ffmpeg"
	"castware.com/transcoding-agent/internal/queue"
	"castware.com/transcoding-agent/internal/recovery"
	"castware.com/transcoding-agent/internal/util"
)

type Runner struct {
	api             *api.Client
	ffmpeg          *ffmpeg.Runner
	ffprobePath     string
	workingInterval time.Duration
	policy          ffmpeg.FilterPolicy
	state           *recovery.Store
	agentID         string
	logger          *slog.Logger
}

type Config struct {
	APIClient       *api.Client
	FFmpeg          *ffmpeg.Runner
	FFprobePath     string
	WorkingInterval time.Duration
	Policy          ffmpeg.FilterPolicy
	State           *recovery.Store
	AgentID         string
	Logger          *slog.Logger
}

func NewRunner(c Config) *Runner {
	return &Runner{
		api:             c.APIClient,
		ffmpeg:          c.FFmpeg,
		ffprobePath:     c.FFprobePath,
		workingInterval: c.WorkingInterval,
		policy:          c.Policy,
		state:           c.State,
		agentID:         c.AgentID,
		logger:          c.Logger,
	}
}

func (r *Runner) Process(ctx context.Context, msg queue.Message) {
	jobID := msg.JobID()
	entryID := msg.EntryID()
	log := r.logger.With("jobId", jobID, "entryId", entryID)

	processStart := time.Now()
	log.Info("job processing start")

	if err := r.state.Save(recovery.State{LastEntryID: entryID, LastJobID: jobID}); err != nil {
		log.Warn("save state", "err", err)
	}

	jobResp, err := r.api.GetJob(ctx, jobID)
	if err != nil {
		log.Error("getJob failed; will redeliver", "err", err)
		return
	}
	job := &jobResp.Job

	if job.QueueMessageID != "" && entryID != "" && job.QueueMessageID != entryID {
		resolved, action := r.resolveQueueMismatch(ctx, jobID, entryID, jobResp, log)
		switch action {
		case mismatchSkip:
			r.terminate(msg, log)
			return
		case mismatchRedeliver:
			return
		}
		jobResp = resolved
		job = &jobResp.Job
	}

	sourcePath := filepath.Join(job.SourceBasePath, job.SourceSubPath, job.SourceFileName)
	startReq := r.buildStartRequest(ctx, sourcePath, entryID, log)

	startResp, err := r.api.Update(ctx, jobID, startReq)
	if err != nil {
		log.Error("start update failed; will redeliver", "err", err)
		return
	}
	if startResp != nil && startResp.Skipped {
		log.Info("start update skipped by server (stale); ack", "reason", startResp.SkipReason)
		r.terminate(msg, log)
		return
	}

	totalSeconds := int64(0)
	if startReq.SourceDuration != "" {
		totalSeconds = hmsToSeconds(startReq.SourceDuration)
	}
	if totalSeconds == 0 && job.SourceSeconds > 0 {
		totalSeconds = job.SourceSeconds
	}

	details := append([]api.JobDetail(nil), job.Details...)
	sort.SliceStable(details, func(i, j int) bool {
		return details[i].SortOrder < details[j].SortOrder
	})

	itemIndex := indexProfileItems(jobResp.Profiles)

	outputs := make([]ffmpeg.OutputSpec, 0, len(details))
	items := make([]*api.ProfileItem, 0, len(details))
	presetIDs := make([]int64, 0, len(details))
	for i := range details {
		d := &details[i]
		item := itemIndex[[2]int64{d.ProfileID, d.PresetID}]
		if item == nil {
			r.reportFail(ctx, jobID, entryID, fmt.Sprintf("profile item not found: profileId=%d presetId=%d", d.ProfileID, d.PresetID), log.With("presetId", d.PresetID, "sortOrder", d.SortOrder))
			r.terminate(msg, log)
			return
		}
		outputs = append(outputs, ffmpeg.OutputSpec{Detail: d, Item: item})
		items = append(items, item)
		presetIDs = append(presetIDs, d.PresetID)
	}

	ffJob, err := ffmpeg.BuildJob(job, outputs, ffmpeg.BuildOptions{Policy: r.policy})
	if err != nil {
		r.reportFail(ctx, jobID, entryID, fmt.Sprintf("build ffmpeg args: %v", err), log)
		r.terminate(msg, log)
		return
	}

	log.Info("transcode begin", "outputs", ffJob.OutputPaths, "presetCount", len(outputs))
	startedAt := time.Now()
	onProgress := r.makeProgressCallback(ctx, jobID, entryID, presetIDs, log)
	result, runErr := r.ffmpeg.Run(ctx, ffJob, ffmpeg.RunOptions{
		TotalSeconds: totalSeconds,
		OnProgress:   onProgress,
	})
	elapsed := time.Since(startedAt)

	if runErr != nil || (result != nil && result.ExitCode != 0) {
		if ctx.Err() != nil {
			log.Info("transcode aborted by shutdown; leaving for redelivery", "elapsedMs", elapsed.Milliseconds())
			return
		}
		tail := ""
		if result != nil {
			tail = result.StderrTail
		}
		var remarks string
		if runErr != nil {
			remarks = fmt.Sprintf("ffmpeg run error: %v; tail: %s", runErr, util.LastLine(tail))
		} else {
			remarks = fmt.Sprintf("ffmpeg exit %d; tail: %s", result.ExitCode, util.LastLine(tail))
		}
		r.reportFail(ctx, jobID, entryID, remarks, log)
		r.terminate(msg, log)
		return
	}

	log.Info("transcode done", "outputSizes", result.OutputSizes, "elapsedMs", elapsed.Milliseconds())

	successLines := make([]api.SuccessLine, 0, len(details))
	for i := range details {
		d := &details[i]
		item := items[i]
		dlog := log.With("presetId", d.PresetID, "sortOrder", d.SortOrder)

		var size int64
		if i < len(result.OutputSizes) {
			size = result.OutputSizes[i]
		}

		line := api.SuccessLine{
			PresetID:       d.PresetID,
			TranscodingSt:  "success",
			TranscodingPrg: 100,
			VideoFileSize:  size,
			ThumbSt:        "pass",
			CatalogSt:      "pass",
			Remarks:        "ok",
		}

		extraRemarks := []string{}
		r.attachThumbnail(ctx, sourcePath, d, item, &line, &extraRemarks, dlog)
		r.attachCatalog(ctx, sourcePath, d, item, totalSeconds, &line, &extraRemarks, dlog)
		if len(extraRemarks) > 0 {
			line.Remarks = strings.Join(extraRemarks, "; ")
		}

		successLines = append(successLines, line)
	}

	successReq := &api.UpdateRequest{
		UpdateMode:   "success",
		RedisEntryID: entryID,
		SuccessLines: successLines,
	}
	successResp, err := r.api.Update(ctx, jobID, successReq)
	if err != nil {
		log.Error("success update failed; will redeliver", "err", err)
		return
	}
	if successResp != nil && successResp.Skipped {
		log.Warn("success update skipped by server (stale); ack anyway", "reason", successResp.SkipReason)
	}

	r.terminate(msg, log)
	log.Info("job complete", "elapsedMs", time.Since(processStart).Milliseconds())
}

func (r *Runner) attachThumbnail(ctx context.Context, sourcePath string, d *api.JobDetail, item *api.ProfileItem, line *api.SuccessLine, remarks *[]string, dlog *slog.Logger) {
	if item.ThumbYn != "Y" {
		return
	}
	format := item.ThumbFormat
	if format == "" {
		format = "jpg"
	}
	base := filenameWithoutExt(d.VideoFilename)
	if base == "" {
		base = fmt.Sprintf("preset_%d", d.PresetID)
	}
	outDir := filepath.Join(d.ThumbBasePath, d.VideoSubPath)
	outPath := filepath.Join(outDir, base+"."+format)

	res, err := r.ffmpeg.RunThumbnail(ctx, &ffmpeg.ThumbnailJob{
		InputPath:   sourcePath,
		OutputPath:  outPath,
		PositionSec: item.ThumbPosition,
	})
	if err != nil {
		dlog.Warn("thumbnail failed", "err", err, "output", outPath)
		line.ThumbSt = "fail"
		line.ThumbPrg = 0
		line.ThumbFileSize = 0
		*remarks = append(*remarks, fmt.Sprintf("thumb fail: %s", util.LastLine(err.Error())))
		return
	}
	dlog.Info("thumbnail done", "output", res.OutputPath, "size", res.FileSize)
	line.ThumbSt = "success"
	line.ThumbPrg = 100
	line.ThumbFileSize = res.FileSize
}

func (r *Runner) attachCatalog(ctx context.Context, sourcePath string, d *api.JobDetail, item *api.ProfileItem, totalSeconds int64, line *api.SuccessLine, remarks *[]string, dlog *slog.Logger) {
	if item.CatalogYn != "Y" {
		return
	}
	if totalSeconds <= 0 {
		dlog.Warn("catalog skipped: source duration unknown")
		line.CatalogSt = "fail"
		*remarks = append(*remarks, "catalog skipped: duration unknown")
		return
	}
	if item.CatalogCount <= 0 {
		dlog.Warn("catalog skipped: catalogCount<=0")
		line.CatalogSt = "fail"
		*remarks = append(*remarks, "catalog skipped: count<=0")
		return
	}
	format := item.CatalogFormat
	if format == "" {
		format = "jpg"
	}
	base := filenameWithoutExt(d.VideoFilename)
	if base == "" {
		base = fmt.Sprintf("preset_%d", d.PresetID)
	}
	outDir := filepath.Join(d.CatalogBasePath, d.VideoSubPath)
	if item.CatalogFolderApplyYn == "Y" {
		outDir = filepath.Join(outDir, "catalog")
	}

	res, err := r.ffmpeg.RunCatalog(ctx, &ffmpeg.CatalogJob{
		InputPath:    sourcePath,
		OutputDir:    outDir,
		FilenameBase: base,
		Format:       format,
		Count:        item.CatalogCount,
		DurationSec:  totalSeconds,
	})
	if err != nil {
		dlog.Warn("catalog failed", "err", err, "outDir", outDir)
		line.CatalogSt = "fail"
		line.CatalogPrg = 0
		*remarks = append(*remarks, fmt.Sprintf("catalog fail: %s", util.LastLine(err.Error())))
		return
	}
	dlog.Info("catalog done", "outDir", res.OutputDir, "count", res.FileCount, "totalSize", res.TotalSize)
	line.CatalogSt = "success"
	line.CatalogPrg = 100
	line.CatalogFileCount = res.FileCount
	line.CatalogFileSize = res.TotalSize
}

func (r *Runner) buildStartRequest(ctx context.Context, sourcePath, entryID string, log *slog.Logger) *api.UpdateRequest {
	req := &api.UpdateRequest{
		UpdateMode:   "start",
		RedisEntryID: entryID,
		AgentID:      r.agentID,
	}

	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	probe, err := ffmpeg.Probe(probeCtx, r.ffprobePath, sourcePath)
	cancel()
	if err != nil {
		log.Warn("ffprobe failed; falling back to os.Stat", "path", sourcePath, "err", err)
	} else {
		if probe.FileSize > 0 {
			size := probe.FileSize
			req.SourceFileSize = &size
		}
		if probe.DurationString != "" {
			req.SourceDuration = probe.DurationString
		}
		if probe.Width > 0 {
			w := probe.Width
			req.SourceWidth = &w
		}
		if probe.Height > 0 {
			h := probe.Height
			req.SourceHeight = &h
		}
	}

	if req.SourceFileSize == nil {
		if fi, ferr := os.Stat(sourcePath); ferr == nil {
			size := fi.Size()
			req.SourceFileSize = &size
		} else {
			log.Warn("source stat failed", "path", sourcePath, "err", ferr)
		}
	}
	return req
}

func (r *Runner) makeProgressCallback(ctx context.Context, jobID int64, entryID string, presetIDs []int64, dlog *slog.Logger) func(int) {
	if r.workingInterval <= 0 || len(presetIDs) == 0 {
		return nil
	}
	var (
		mu      sync.Mutex
		lastAt  time.Time
		lastPct = -1
	)
	return func(percent int) {
		mu.Lock()
		if percent <= lastPct {
			mu.Unlock()
			return
		}
		if !lastAt.IsZero() && time.Since(lastAt) < r.workingInterval {
			mu.Unlock()
			return
		}
		lastAt = time.Now()
		lastPct = percent
		mu.Unlock()

		if ctx.Err() != nil {
			return
		}
		lines := make([]api.WorkingLine, 0, len(presetIDs))
		for _, pid := range presetIDs {
			lines = append(lines, api.WorkingLine{
				PresetID:       pid,
				TranscodingSt:  "working",
				TranscodingPrg: percent,
				ThumbSt:        "pass",
				CatalogSt:      "pass",
			})
		}
		req := &api.UpdateRequest{
			UpdateMode:   "working",
			RedisEntryID: entryID,
			WorkingLines: lines,
		}
		body, _ := json.Marshal(req)
		if _, err := r.api.Update(ctx, jobID, req); err != nil {
			dlog.Warn("working update failed (continuing)", "err", err, "percent", percent)
			return
		}
		dlog.Info("progress report sent to API", "body", string(body))
	}
}

func (r *Runner) terminate(msg queue.Message, log *slog.Logger) {
	if err := msg.Ack(); err != nil {
		log.Warn("ack failed", "err", err)
	}
	if err := r.state.Clear(); err != nil {
		log.Warn("clear state", "err", err)
	}
}

func (r *Runner) reportFail(ctx context.Context, jobID int64, entryID, remarks string, log *slog.Logger) {
	log.Error("job fail", "remarks", remarks)
	req := &api.UpdateRequest{
		UpdateMode:   "fail",
		RedisEntryID: entryID,
		JobRemarks:   util.Truncate(remarks, 1000),
	}
	if _, err := r.api.Update(ctx, jobID, req); err != nil {
		log.Error("fail update failed", "err", err)
	}
}

type mismatchAction int

const (
	mismatchProceed mismatchAction = iota
	mismatchSkip
	mismatchRedeliver
)

// resolveQueueMismatch 는 수신 entryId 와 DB queueMessageId 가 다를 때 처리 방향을 정한다.
// NATS 에서 두 값은 모두 stream sequence(정수) 다.
//   - entryId < queueMessageId : 재작업으로 대체된 옛 메시지 → skip(ack)
//   - entryId > queueMessageId : 웹이 재작업 메시지를 publish 한 직후 아직 DB commit 전.
//     commit 이 반영될 때까지 GetJob 을 재조회한 뒤 진행한다.
func (r *Runner) resolveQueueMismatch(ctx context.Context, jobID int64, entryID string, jobResp *api.JobResponse, log *slog.Logger) (*api.JobResponse, mismatchAction) {
	got, gotOK := parseSeq(entryID)
	cur, curOK := parseSeq(jobResp.Job.QueueMessageID)
	if !gotOK || !curOK || got < cur {
		log.Info("stale message; ack and skip", "jobQueueMessageId", jobResp.Job.QueueMessageID)
		return nil, mismatchSkip
	}

	log.Info("entryId ahead of DB queueMessageId; awaiting web commit", "jobQueueMessageId", jobResp.Job.QueueMessageID)
	deadline := time.Now().Add(15 * time.Second)
	for attempt := 1; ; attempt++ {
		select {
		case <-ctx.Done():
			return nil, mismatchRedeliver
		case <-time.After(500 * time.Millisecond):
		}

		resp, err := r.api.GetJob(ctx, jobID)
		if err != nil {
			log.Warn("refetch during queue mismatch failed; will redeliver", "attempt", attempt, "err", err)
			return nil, mismatchRedeliver
		}

		if resp.Job.QueueMessageID == entryID {
			log.Info("queueMessageId caught up; proceeding", "attempts", attempt)
			return resp, mismatchProceed
		}
		if freshCur, ok := parseSeq(resp.Job.QueueMessageID); ok && freshCur > got {
			log.Info("superseded by newer rework; ack and skip", "jobQueueMessageId", resp.Job.QueueMessageID)
			return nil, mismatchSkip
		}
		if time.Now().After(deadline) {
			log.Warn("queueMessageId did not catch up before deadline; proceeding", "jobQueueMessageId", resp.Job.QueueMessageID)
			return resp, mismatchProceed
		}
	}
}

func parseSeq(s string) (uint64, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func indexProfileItems(profiles []api.Profile) map[[2]int64]*api.ProfileItem {
	m := make(map[[2]int64]*api.ProfileItem)
	for pi := range profiles {
		for ii := range profiles[pi].Items {
			it := &profiles[pi].Items[ii]
			m[[2]int64{it.ProfileID, it.PresetID}] = it
		}
	}
	return m
}

func filenameWithoutExt(name string) string {
	ext := filepath.Ext(name)
	if ext == "" {
		return name
	}
	return strings.TrimSuffix(name, ext)
}

func hmsToSeconds(s string) int64 {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 3 {
		return 0
	}
	var total int64
	mult := int64(3600)
	for _, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 {
			return 0
		}
		total += n * mult
		mult /= 60
	}
	return total
}
