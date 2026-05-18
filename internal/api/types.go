// Package api 는 트랜스코딩 API 서버와 주고받는 요청/응답 데이터 구조와
// HTTP 클라이언트를 정의한다. 이 파일(types.go)은 JSON 직렬화 구조체만 담는다.
package api

// InitRequest 는 에이전트 기동 시 /init 으로 보내는 요청이다.
// EntryID/JobID 는 직전 세션이 처리하던 작업이 있을 때만 복구 힌트로 채운다.
type InitRequest struct {
	AgentName string  `json:"agentName"`
	EntryID   *string `json:"entryId,omitempty"`
	JobID     *int64  `json:"jobId,omitempty"`
}

// InitResponse 는 /init 응답이다. 큐 접속 정보와 복구 정보를 담는다.
// Code 가 "00" 이면 성공.
type InitResponse struct {
	Code           string    `json:"code"`
	Message        string    `json:"message"`
	AgentName      string    `json:"agentName"`
	APIEndpointURL string    `json:"apiEndpointUrl"`
	Queue          QueueInfo `json:"queue"`
	Recovery       Recovery  `json:"recovery"`
}

// QueueInfo 는 작업 메시지를 수신할 큐 접속 정보다(현재 NATS 만 지원).
type QueueInfo struct {
	Type          string   `json:"type"`          // 큐 종류 ("nats")
	Host          string   `json:"host"`          // NATS 호스트 (natsServers 미제공 시 사용)
	Port          int      `json:"port"`          // NATS 포트 (natsServers 미제공 시 사용)
	StreamKey     string   `json:"streamKey"`     // JetStream 스트림 이름
	ConsumerGroup string   `json:"consumerGroup"` // consumer 그룹명 (우선 사용)
	ConsumerName  string   `json:"consumerName"`  // consumer 이름 (그룹 미제공 시 사용)
	Subject       *string  `json:"subject"`       // 구독 subject (선택)
	NatsServers   []string `json:"natsServers"`   // NATS 서버 URL 목록
}

// Recovery 는 /init 응답에 담기는 복구 처리 결과다.
type Recovery struct {
	UpdatedFail    bool    `json:"updatedFail"`    // 서버가 이전 작업을 실패 처리했는지 여부
	PendingEntryID *string `json:"pendingEntryId"` // 큐에 남아있는 미처리 메시지의 entryId
	PendingJobID   *int64  `json:"pendingJobId"`   // 큐에 남아있는 미처리 메시지의 jobId
}

// JobResponse 는 /jobs/{id} 응답이다. 작업 본문과 프로필 목록을 담는다.
type JobResponse struct {
	Code     string    `json:"code"`
	Message  string    `json:"message"`
	Job      Job       `json:"job"`
	Profiles []Profile `json:"profiles"`
}

// Job 은 처리할 작업 1건의 전체 정보다.
// 원본 영상(Source*)과 큐 메시지(Queue*) 메타데이터, 그리고 출력 단위 목록(Details)을 담는다.
type Job struct {
	JobID           int64   `json:"jobId"`
	ProfileID       int64   `json:"profileId"`
	JobSt           string  `json:"jobSt"`
	JobPrg          int     `json:"jobPrg"`
	TranscodingPrg  int     `json:"transcodingPrg"`
	ThumbPrg        int     `json:"thumbPrg"`
	CatalogPrg      int     `json:"catalogPrg"`
	SourceStorageID int64   `json:"sourceStorageId"`
	SourceBasePath  string  `json:"sourceBasePath"`
	SourceSubPath   string  `json:"sourceSubPath"`
	SourceFileName  string  `json:"sourceFileName"`
	SourceDuration  string  `json:"sourceDuration"`
	SourceSeconds   int64   `json:"sourceSeconds"`
	SourceWidth     int     `json:"sourceWidth"`
	SourceHeight    int     `json:"sourceHeight"`
	SourceCID       string  `json:"sourcecid"`
	CaptionYn       string  `json:"captionYn"`
	CaptionFileName *string `json:"captionFileName"`
	QueueType       string  `json:"queueType"`
	// QueueMessageID 는 DB에 기록된 큐 메시지 ID(NATS 에선 stream sequence).
	// 수신한 entryId 와 다르면 재작업/지연 상황으로 보고 보정한다(resolveQueueMismatch 참고).
	QueueMessageID     string      `json:"queueMessageId"`
	QueueStreamIP      string      `json:"queueStreamIp"`
	QueueStreamPort    int         `json:"queueStreamPort"`
	QueueStreamKey     string      `json:"queueStreamKey"`
	QueueStreamSubject *string     `json:"queueStreamSubject"`
	NotifyID           int64       `json:"notifyId"`
	NotifyYn           string      `json:"notifyYn"`
	NotifyDt           *string     `json:"notifyDt"`
	LicType            string      `json:"licType"`
	JobRemarks         *string     `json:"jobRemarks"`
	Details            []JobDetail `json:"details"`
}

// JobDetail 은 작업 안의 출력 단위 1건이다(프리셋 1개당 1건).
// 출력 영상/썸네일/카탈로그의 저장 경로와 파일명, 진행 상태를 담는다.
type JobDetail struct {
	ProfileID       int64   `json:"profileId"`
	PresetID        int64   `json:"presetId"`
	SortOrder       int     `json:"sortOrder"`
	TranscodingSt   string  `json:"transcodingSt"`
	TranscodingPrg  int     `json:"transcodingPrg"`
	ThumbSt         string  `json:"thumbSt"`
	ThumbPrg        int     `json:"thumbPrg"`
	CatalogSt       string  `json:"catalogSt"`
	CatalogPrg      int     `json:"catalogPrg"`
	VideoStorageID  int64   `json:"videoStorageId"`
	VideoBasePath   string  `json:"videoBasePath"`
	ThumbBasePath   string  `json:"thumbBasePath"`
	CatalogBasePath string  `json:"catalogBasePath"`
	VideoSubPath    string  `json:"videoSubPath"`
	VideoFilename   string  `json:"videoFilename"`
	VideoDuration   string  `json:"videoDuration"`
	VideoWidth      int     `json:"videoWidth"`
	VideoHeight     int     `json:"videoHeight"`
	Remarks         *string `json:"remarks"`
}

// Profile 은 인코딩 프로필이다. 여러 프리셋 항목(Items)을 묶는다.
type Profile struct {
	ProfileID   int64         `json:"profileId"`
	ProfileNm   string        `json:"profileNm"`
	PresetCount int           `json:"presetCount"`
	Remarks     *string       `json:"remarks"`
	RegDt       *string       `json:"regDt"`
	UpdDt       *string       `json:"updDt"`
	Items       []ProfileItem `json:"items"`
}

// ProfileItem 은 프로필 안의 프리셋 항목 1건이다.
// 회전/화면비 모드, 썸네일·카탈로그 생성 옵션과 실제 인코딩 프리셋(Preset)을 담는다.
type ProfileItem struct {
	ProfileID            int64   `json:"profileId"`
	PresetID             int64   `json:"presetId"`
	SortOrder            int     `json:"sortOrder"`
	RotationMode         string  `json:"rotationMode"`
	AspectRatioMode      string  `json:"aspectRatioMode"`
	ThumbYn              string  `json:"thumbYn"`
	ThumbFormat          string  `json:"thumbFormat"`
	ThumbPosition        int     `json:"thumbPosition"`
	CatalogYn            string  `json:"catalogYn"`
	CatalogFormat        string  `json:"catalogFormat"`
	CatalogCount         int     `json:"catalogCount"`
	CatalogFolderApplyYn string  `json:"catalogFolderApplyYn"`
	RegDt                *string `json:"regDt"`
	UpdDt                *string `json:"updDt"`
	Preset               Preset  `json:"preset"`
}

// Preset 은 ffmpeg 인코딩 파라미터 묶음이다.
// 해상도/코덱/비트레이트/CRF 등 출력 영상의 인코딩 설정을 정의한다.
type Preset struct {
	PresetID        int64   `json:"presetId"`
	PresetNm        string  `json:"presetNm"`
	PresetDesc      string  `json:"presetDesc"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	VideoCodec      string  `json:"videoCodec"`
	VideoBitrate    string  `json:"videoBitrate"`
	AudioCodec      string  `json:"audioCodec"`
	AudioBitrate    string  `json:"audioBitrate"`
	AudioSamplerate int     `json:"audioSamplerate"`
	Prefix          *string `json:"prefix"`
	Postfix         *string `json:"postfix"`
	Format          string  `json:"format"`
	GpuYn           string  `json:"gpuYn"`
	EncodingType    string  `json:"encodingType"`
	CrfValue        int     `json:"crfValue"`
	EncodingPreset  string  `json:"encodingPreset"`
	EncodingProfile string  `json:"encodingProfile"`
	EncodingLevel   string  `json:"encodingLevel"`
	Category        string  `json:"category"`
	ExtraCommand    *string `json:"extracommand"`
}

// UpdateRequest 는 작업 진행 상황을 서버에 보고하는 /jobs/{id}/update 요청이다.
// UpdateMode 값에 따라 의미가 달라진다: "start"(시작), "working"(진행 중),
// "success"(완료), "fail"(실패). 모드별로 채우는 필드가 다르다.
type UpdateRequest struct {
	UpdateMode     string        `json:"updateMode"`
	RedisEntryID   string        `json:"redisEntryId,omitempty"`
	SourceFileSize *int64        `json:"sourceFileSize,omitempty"`
	SourceDuration string        `json:"sourceDuration,omitempty"`
	SourceWidth    *int          `json:"sourceWidth,omitempty"`
	SourceHeight   *int          `json:"sourceHeight,omitempty"`
	AgentID        string        `json:"agentId,omitempty"`
	JobRemarks     string        `json:"jobRemarks,omitempty"`
	WorkingLines   []WorkingLine `json:"workingLines,omitempty"`
	SuccessLines   []SuccessLine `json:"successLines,omitempty"`
}

// WorkingLine 은 "working" 보고 시 프리셋별 진행률을 담는 한 줄이다.
type WorkingLine struct {
	PresetID       int64  `json:"presetId"`
	TranscodingSt  string `json:"transcodingSt"`
	TranscodingPrg int    `json:"transcodingPrg"`
	ThumbSt        string `json:"thumbSt,omitempty"`
	ThumbPrg       int    `json:"thumbPrg,omitempty"`
	CatalogSt      string `json:"catalogSt,omitempty"`
	CatalogPrg     int    `json:"catalogPrg,omitempty"`
	Remarks        string `json:"remarks,omitempty"`
}

// SuccessLine 은 "success" 보고 시 프리셋별 결과물 정보를 담는 한 줄이다.
// 출력 영상·썸네일·카탈로그의 크기/개수/해상도 등 최종 산출물 메타데이터를 포함한다.
type SuccessLine struct {
	PresetID         int64  `json:"presetId"`
	TranscodingSt    string `json:"transcodingSt"`
	TranscodingPrg   int    `json:"transcodingPrg"`
	VideoFileSize    int64  `json:"videoFileSize,omitempty"`
	VideoDuration    string `json:"videoDuration,omitempty"`
	VideoWidth       int    `json:"videoWidth,omitempty"`
	VideoHeight      int    `json:"videoHeight,omitempty"`
	ThumbSt          string `json:"thumbSt,omitempty"`
	ThumbPrg         int    `json:"thumbPrg,omitempty"`
	ThumbFileSize    int64  `json:"thumbFileSize,omitempty"`
	CatalogSt        string `json:"catalogSt,omitempty"`
	CatalogPrg       int    `json:"catalogPrg,omitempty"`
	CatalogFileCount int    `json:"catalogFileCount,omitempty"`
	CatalogFileSize  int64  `json:"catalogFileSize,omitempty"`
	Remarks          string `json:"remarks,omitempty"`
}

// UpdateResponse 는 /jobs/{id}/update 응답이다.
// Skipped=true 는 서버가 이 보고를 stale(낡은 메시지) 로 판단해 무시했다는 뜻이다.
type UpdateResponse struct {
	Code       string `json:"code"`       // 결과 코드 ("00" 이면 성공)
	Message    string `json:"message"`    // 결과 메시지
	OK         bool   `json:"ok"`         // 처리 성공 여부
	JobID      int64  `json:"jobId"`      // 작업 ID
	JobSt      string `json:"jobSt"`      // 갱신 후 작업 상태
	Skipped    bool   `json:"skipped"`    // 서버가 보고를 무시했는지 여부
	SkipReason string `json:"skipReason"` // 무시한 이유
}
