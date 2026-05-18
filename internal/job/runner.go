// Package job 는 큐에서 받은 작업 1건을 끝까지 처리하는 오케스트레이션을 담당한다.
// 작업 조회 → 시작 보고 → 트랜스코딩 → 썸네일/카탈로그 → 완료 보고 → ack 순으로 진행한다.
package job

import (
	"context"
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

// Runner 는 작업 처리에 필요한 의존성을 묶은 처리기다.
type Runner struct {
	api             *api.Client         // API 서버 클라이언트
	ffmpeg          *ffmpeg.Runner      // ffmpeg 실행기
	ffprobePath     string              // ffprobe 실행파일 경로
	workingInterval time.Duration       // 진행률 보고 최소 간격
	policy          ffmpeg.FilterPolicy // 회전/화면비 기본 정책
	state           *recovery.Store     // 복구용 상태 저장소
	agentID         string              // 에이전트 식별자
	logger          *slog.Logger
}

// Config 는 NewRunner 에 전달하는 의존성 묶음이다.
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

// NewRunner 는 Config 로부터 Runner 를 생성한다.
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

// Process 는 큐 메시지 1건을 받아 트랜스코딩 작업 전체를 처리한다.
// 처리 도중 일시적 오류로 return 하면 메시지를 ack 하지 않아 큐가 재전달(redeliver)한다.
// 영구 실패나 stale 메시지는 terminate 로 ack 해 큐에서 제거한다.
func (r *Runner) Process(ctx context.Context, msg queue.Message) {
	jobID := msg.JobID()
	entryID := msg.EntryID()
	log := r.logger.With("jobId", jobID, "entryId", entryID)

	processStart := time.Now()
	log.Info("job processing start")

	// 처리 중 크래시에 대비해 현재 작업 정보를 상태 파일에 기록한다.
	if err := r.state.Save(recovery.State{LastEntryID: entryID, LastJobID: jobID}); err != nil {
		log.Warn("save state", "err", err)
	}

	// 작업 상세 정보를 조회한다. 실패 시 ack 하지 않아 재전달된다.
	jobResp, err := r.api.GetJob(ctx, jobID)
	if err != nil {
		log.Error("getJob failed; will redeliver", "err", err)
		return
	}
	job := &jobResp.Job

	// 수신 entryId 와 DB의 queueMessageId 가 다르면 재작업/지연 상황을 보정한다.
	if job.QueueMessageID != "" && entryID != "" && job.QueueMessageID != entryID {
		resolved, action := r.resolveQueueMismatch(ctx, jobID, entryID, jobResp, log)
		switch action {
		case mismatchSkip:
			// 낡은 메시지 → ack 하고 종료.
			r.terminate(msg, log)
			return
		case mismatchRedeliver:
			// 불확실 → ack 하지 않고 재전달 유도.
			return
		}
		// mismatchProceed: 최신화된 응답으로 계속 진행.
		jobResp = resolved
		job = &jobResp.Job
	}

	// 원본 파일 경로 조합 후, ffprobe 로 메타데이터를 채운 "start" 보고를 만든다.
	sourcePath := filepath.Join(job.SourceBasePath, job.SourceSubPath, job.SourceFileName)
	startReq := r.buildStartRequest(ctx, sourcePath, entryID, log)

	// 작업 시작을 서버에 보고한다.
	startResp, err := r.api.Update(ctx, jobID, startReq)
	if err != nil {
		log.Error("start update failed; will redeliver", "err", err)
		return
	}
	// 서버가 stale 로 판단해 보고를 무시하면 작업 안 하고 ack 만 한다.
	if startResp != nil && startResp.Skipped {
		log.Info("start update skipped by server (stale); ack", "reason", startResp.SkipReason)
		r.terminate(msg, log)
		return
	}

	// 진행률 % 계산용 전체 길이: ffprobe 결과 우선, 없으면 DB의 sourceSeconds.
	totalSeconds := int64(0)
	if startReq.SourceDuration != "" {
		totalSeconds = hmsToSeconds(startReq.SourceDuration)
	}
	if totalSeconds == 0 && job.SourceSeconds > 0 {
		totalSeconds = job.SourceSeconds
	}

	// 출력 단위(detail)를 SortOrder 순으로 정렬한다(원본 슬라이스는 건드리지 않음).
	details := append([]api.JobDetail(nil), job.Details...)
	sort.SliceStable(details, func(i, j int) bool {
		return details[i].SortOrder < details[j].SortOrder
	})

	// (profileId, presetId) → ProfileItem 조회용 인덱스.
	itemIndex := indexProfileItems(jobResp.Profiles)

	// 각 detail 에 대응하는 ProfileItem 을 찾아 ffmpeg 출력 명세로 변환한다.
	outputs := make([]ffmpeg.OutputSpec, 0, len(details))
	items := make([]*api.ProfileItem, 0, len(details))
	presetIDs := make([]int64, 0, len(details))
	for i := range details {
		d := &details[i]
		item := itemIndex[[2]int64{d.ProfileID, d.PresetID}]
		if item == nil {
			// 대응 프리셋이 없으면 영구 실패로 보고하고 ack.
			r.reportFail(ctx, jobID, entryID, fmt.Sprintf("profile item not found: profileId=%d presetId=%d", d.ProfileID, d.PresetID), log.With("presetId", d.PresetID, "sortOrder", d.SortOrder))
			r.terminate(msg, log)
			return
		}
		outputs = append(outputs, ffmpeg.OutputSpec{Detail: d, Item: item})
		items = append(items, item)
		presetIDs = append(presetIDs, d.PresetID)
	}

	// ffmpeg 인자를 구성한다(입력 1개 → 출력 N개).
	ffJob, err := ffmpeg.BuildJob(sourcePath, outputs, ffmpeg.BuildOptions{Policy: r.policy})
	if err != nil {
		r.reportFail(ctx, jobID, entryID, fmt.Sprintf("build ffmpeg args: %v", err), log)
		r.terminate(msg, log)
		return
	}

	// 트랜스코딩 실행. 진행률 콜백으로 주기적 "working" 보고를 보낸다.
	log.Info("transcode begin", "outputs", ffJob.OutputPaths, "presetCount", len(outputs))
	startedAt := time.Now()
	onProgress := r.makeProgressCallback(ctx, jobID, entryID, presetIDs, log)
	result, runErr := r.ffmpeg.Run(ctx, ffJob, ffmpeg.RunOptions{
		TotalSeconds: totalSeconds,
		OnProgress:   onProgress,
	})
	elapsed := time.Since(startedAt)

	// ffmpeg 오류 또는 비정상 종료 코드 처리.
	if runErr != nil || (result != nil && result.ExitCode != 0) {
		// 종료 신호로 중단된 경우는 실패가 아니라 재전달 대상.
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

	// 출력별로 썸네일·카탈로그를 만들고 완료 보고용 SuccessLine 을 구성한다.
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

		// 썸네일/카탈로그는 부가 산출물이라 실패해도 작업 전체를 실패로 보지 않는다.
		extraRemarks := []string{}
		r.attachThumbnail(ctx, sourcePath, d, item, &line, &extraRemarks, dlog)
		r.attachCatalog(ctx, sourcePath, d, item, totalSeconds, &line, &extraRemarks, dlog)
		if len(extraRemarks) > 0 {
			line.Remarks = strings.Join(extraRemarks, "; ")
		}

		successLines = append(successLines, line)
	}

	// 완료를 서버에 보고한다.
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
	// 서버가 stale 로 무시해도 ffmpeg 는 이미 끝났으므로 그대로 ack 한다.
	if successResp != nil && successResp.Skipped {
		log.Warn("success update skipped by server (stale); ack anyway", "reason", successResp.SkipReason)
	}

	// 메시지 ack + 상태 파일 정리.
	r.terminate(msg, log)
	log.Info("job complete", "elapsedMs", time.Since(processStart).Milliseconds())
}

// attachThumbnail 은 ThumbYn=="Y" 인 경우 썸네일을 만들고 결과를 line 에 반영한다.
// 실패해도 line.ThumbSt 를 "fail" 로 표시할 뿐 작업 전체를 중단하지 않는다.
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

// attachCatalog 은 CatalogYn=="Y" 인 경우 카탈로그 이미지들을 만들고 결과를 line 에 반영한다.
// 영상 길이를 모르거나 장수가 0 이하면 생성을 건너뛰고 "fail" 로 표시한다.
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
	// CatalogFolderApplyYn=="Y" 면 별도 "catalog" 하위 폴더에 저장한다.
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

// buildStartRequest 는 "start" 보고용 요청을 만든다.
// ffprobe 로 원본 영상의 크기/길이/해상도를 채우고, ffprobe 실패 시 파일 크기만 os.Stat 로 보완한다.
func (r *Runner) buildStartRequest(ctx context.Context, sourcePath, entryID string, log *slog.Logger) *api.UpdateRequest {
	req := &api.UpdateRequest{
		UpdateMode:   "start",
		RedisEntryID: entryID,
		AgentID:      r.agentID,
	}

	// ffprobe 분석에는 30초 제한을 둔다.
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

	// ffprobe 가 크기를 못 채웠으면 os.Stat 로 보완한다.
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

// makeProgressCallback 은 ffmpeg 진행률 콜백을 만든다.
// 진행률이 올라가고 직전 보고로부터 workingInterval 이 지났을 때만 "working" 보고를 보낸다.
// (보고 빈도 제한 — API 부하 방지). ffmpeg 가 여러 고루틴에서 호출하므로 mutex 로 보호한다.
func (r *Runner) makeProgressCallback(ctx context.Context, jobID int64, entryID string, presetIDs []int64, dlog *slog.Logger) func(int) {
	if r.workingInterval <= 0 || len(presetIDs) == 0 {
		return nil
	}
	var (
		mu      sync.Mutex
		lastAt  time.Time // 마지막 보고 시각
		lastPct = -1      // 마지막 보고 진행률
	)
	return func(percent int) {
		mu.Lock()
		// 진행률이 안 올랐으면 보고 생략.
		if percent <= lastPct {
			mu.Unlock()
			return
		}
		// 보고 간격이 안 됐으면 생략(throttle).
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
		// 진행률 보고 실패는 무시하고 트랜스코딩을 계속 진행한다.
		if _, err := r.api.Update(ctx, jobID, req); err != nil {
			dlog.Warn("working update failed (continuing)", "err", err, "percent", percent)
		}
	}
}

// terminate 는 메시지를 ack 해 큐에서 제거하고 복구용 상태 파일을 비운다.
// 작업이 완료됐거나 더 처리할 필요가 없을 때 호출한다.
func (r *Runner) terminate(msg queue.Message, log *slog.Logger) {
	if err := msg.Ack(); err != nil {
		log.Warn("ack failed", "err", err)
	}
	if err := r.state.Clear(); err != nil {
		log.Warn("clear state", "err", err)
	}
}

// reportFail 은 작업 실패를 서버에 "fail" 모드로 보고한다(remarks 는 1000자로 자름).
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

// mismatchAction 은 큐 메시지 불일치 시의 처리 방향이다.
type mismatchAction int

const (
	mismatchProceed   mismatchAction = iota // 보정 완료, 작업 계속 진행
	mismatchSkip                            // 낡은 메시지, ack 후 폐기
	mismatchRedeliver                       // 불확실, ack 안 하고 재전달 유도
)

// resolveQueueMismatch 는 수신 entryId 와 DB queueMessageId 가 다를 때 처리 방향을 정한다.
// NATS 에서 두 값은 모두 stream sequence(정수) 다.
//   - entryId < queueMessageId : 재작업으로 대체된 옛 메시지 → skip(ack)
//   - entryId > queueMessageId : 웹이 재작업 메시지를 publish 한 직후 아직 DB commit 전.
//     commit 이 반영될 때까지 GetJob 을 재조회한 뒤 진행한다.
func (r *Runner) resolveQueueMismatch(ctx context.Context, jobID int64, entryID string, jobResp *api.JobResponse, log *slog.Logger) (*api.JobResponse, mismatchAction) {
	got, gotOK := parseSeq(entryID)
	cur, curOK := parseSeq(jobResp.Job.QueueMessageID)
	// 파싱 불가하거나 entryId < queueMessageId 면 옛 메시지 → skip.
	if !gotOK || !curOK || got < cur {
		log.Info("stale message; ack and skip", "jobQueueMessageId", jobResp.Job.QueueMessageID)
		return nil, mismatchSkip
	}

	// 여기까지 왔으면 entryId > queueMessageId: 웹 commit 이 늦은 상황.
	// 최대 15초간 GetJob 을 재조회하며 DB 가 따라잡길 기다린다.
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

		// DB가 우리 메시지를 따라잡음 → 진행.
		if resp.Job.QueueMessageID == entryID {
			log.Info("queueMessageId caught up; proceeding", "attempts", attempt)
			return resp, mismatchProceed
		}
		// 우리 메시지보다 더 새로운 재작업이 등록됨 → skip.
		if freshCur, ok := parseSeq(resp.Job.QueueMessageID); ok && freshCur > got {
			log.Info("superseded by newer rework; ack and skip", "jobQueueMessageId", resp.Job.QueueMessageID)
			return nil, mismatchSkip
		}
		// 마감까지 안 따라잡았으면 그냥 진행한다(작업 누락 방지).
		if time.Now().After(deadline) {
			log.Warn("queueMessageId did not catch up before deadline; proceeding", "jobQueueMessageId", resp.Job.QueueMessageID)
			return resp, mismatchProceed
		}
	}
}

// parseSeq 는 NATS stream sequence 문자열을 uint64 로 파싱한다. 실패 시 ok=false.
func parseSeq(s string) (uint64, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// indexProfileItems 는 (profileId, presetId) 키로 ProfileItem 을 빠르게 찾는 맵을 만든다.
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

// filenameWithoutExt 는 파일명에서 확장자를 떼어낸다.
func filenameWithoutExt(name string) string {
	ext := filepath.Ext(name)
	if ext == "" {
		return name
	}
	return strings.TrimSuffix(name, ext)
}

// hmsToSeconds 는 "HH:MM:SS" 문자열을 초로 변환한다. 형식이 어긋나면 0을 반환한다.
func hmsToSeconds(s string) int64 {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 3 {
		return 0
	}
	var total int64
	mult := int64(3600) // 시→3600, 분→60, 초→1 순으로 가중치 적용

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
