package api

type InitRequest struct {
	AgentName string  `json:"agentName"`
	EntryID   *string `json:"entryId,omitempty"`
	JobID     *int64  `json:"jobId,omitempty"`
}

type InitResponse struct {
	Code           string    `json:"code"`
	Message        string    `json:"message"`
	AgentName      string    `json:"agentName"`
	APIEndpointURL string    `json:"apiEndpointUrl"`
	Queue          QueueInfo `json:"queue"`
	Recovery       Recovery  `json:"recovery"`
}

type QueueInfo struct {
	Type          string   `json:"type"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	StreamKey     string   `json:"streamKey"`
	ConsumerGroup string   `json:"consumerGroup"`
	ConsumerName  string   `json:"consumerName"`
	Subject       *string  `json:"subject"`
	NatsServers   []string `json:"natsServers"`
}

type Recovery struct {
	UpdatedFail    bool    `json:"updatedFail"`
	PendingEntryID *string `json:"pendingEntryId"`
	PendingJobID   *int64  `json:"pendingJobId"`
}

type JobResponse struct {
	Code     string    `json:"code"`
	Message  string    `json:"message"`
	Job      Job       `json:"job"`
	Profiles []Profile `json:"profiles"`
}

type Job struct {
	JobID              int64       `json:"jobId"`
	ProfileID          int64       `json:"profileId"`
	JobSt              string      `json:"jobSt"`
	JobPrg             int         `json:"jobPrg"`
	TranscodingPrg     int         `json:"transcodingPrg"`
	ThumbPrg           int         `json:"thumbPrg"`
	CatalogPrg         int         `json:"catalogPrg"`
	SourceStorageID    int64       `json:"sourceStorageId"`
	SourceBasePath     string      `json:"sourceBasePath"`
	SourceSubPath      string      `json:"sourceSubPath"`
	SourceFileName     string      `json:"sourceFileName"`
	SourceDuration     string      `json:"sourceDuration"`
	SourceSeconds      int64       `json:"sourceSeconds"`
	SourceWidth        int         `json:"sourceWidth"`
	SourceHeight       int         `json:"sourceHeight"`
	SourceCID          string      `json:"sourcecid"`
	CaptionYn          string      `json:"captionYn"`
	CaptionFileName    *string     `json:"captionFileName"`
	QueueType          string      `json:"queueType"`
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

type Profile struct {
	ProfileID    int64         `json:"profileId"`
	ProfileNm    string        `json:"profileNm"`
	PresetCount  int           `json:"presetCount"`
	Remarks      *string       `json:"remarks"`
	RegDt        *string       `json:"regDt"`
	UpdDt        *string       `json:"updDt"`
	Items        []ProfileItem `json:"items"`
}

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
	ExtraCommand   *string `json:"extracommand"`
}

type UpdateRequest struct {
	UpdateMode     string         `json:"updateMode"`
	RedisEntryID   string         `json:"redisEntryId,omitempty"`
	SourceFileSize *int64         `json:"sourceFileSize,omitempty"`
	SourceDuration string         `json:"sourceDuration,omitempty"`
	SourceWidth    *int           `json:"sourceWidth,omitempty"`
	SourceHeight   *int           `json:"sourceHeight,omitempty"`
	AgentID        string         `json:"agentId,omitempty"`
	JobRemarks     string         `json:"jobRemarks,omitempty"`
	WorkingLines   []WorkingLine  `json:"workingLines,omitempty"`
	SuccessLines   []SuccessLine  `json:"successLines,omitempty"`
}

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

type UpdateResponse struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	OK         bool   `json:"ok"`
	JobID      int64  `json:"jobId"`
	JobSt      string `json:"jobSt"`
	Skipped    bool   `json:"skipped"`
	SkipReason string `json:"skipReason"`
}
