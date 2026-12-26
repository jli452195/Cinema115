package model

import "time"

// EpisodeFillJob 仅用于展示，投递参数和凭据摘要保存在内部记录中。
type EpisodeFillJob struct {
	ExcludedCount  int                `json:"excludedCount,omitempty"`
	Dismissed      bool               `json:"dismissed,omitempty"`
	ID             string             `json:"id"`
	TMDBID         int                `json:"tmdbId"`
	Source         string             `json:"source"`
	Delivery       string             `json:"delivery"`
	Strategy       string             `json:"strategy"`
	Status         string             `json:"status"`
	Stage          string             `json:"stage"`
	Message        string             `json:"message"`
	OutputDir      string             `json:"outputDir"`
	CreatedAt      time.Time          `json:"createdAt"`
	UpdatedAt      time.Time          `json:"updatedAt"`
	Total          int                `json:"total"`
	WrittenCount   int                `json:"writtenCount"`
	InLibraryCount int                `json:"inLibraryCount"`
	FailedCount    int                `json:"failedCount"`
	CleanupWarning string             `json:"cleanupWarning"`
	Batches        []EpisodeFillBatch `json:"batches"`
	Items          []EpisodeFillItem  `json:"items"`
}

type EpisodeFillBatch struct {
	Index    int    `json:"index"`
	TaskID   string `json:"ed2kShareTaskId"`
	Status   string `json:"status"`
	Message  string `json:"message"`
	ShareURL string `json:"shareUrl"`
	Written  int    `json:"written"`
	Total    int    `json:"total"`
}

type EpisodeKey struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

type EpisodeFillItem struct {
	RelayJobID string `json:"relayJobId,omitempty"`
	EpisodeKey
	CandidateID string `json:"candidateId"`
	FileName    string `json:"fileName"`
	BatchIndex  int    `json:"batchIndex"`
	TaskID      string `json:"ed2kShareTaskId"`
	Status      string `json:"status"`
	WrittenPath string `json:"writtenPath"`
	Message     string `json:"message"`
}

// EpisodeFillTarget 保存归属与生成选项指纹，不保存原始凭据和提取码。
type EpisodeFillTarget struct {
	TargetID                           string
	AccountID, UID, CredentialScope    string
	OutputDir, StagingCID, StagingPath string
	SettingsDigest                     string
}

type EpisodeFillDispatch struct {
	InitialPolicy string `json:"initialPolicy,omitempty"`
	RequestID     string
	Links         []string
	// 仅用于精准转分享，敏感的发布回执一并密封，旧任务默认为原链直出。
	Reshare     bool   `json:"reshare,omitempty"`
	Publication string `json:"publication,omitempty"`
	// 声明单集可能在执行时才确认来自自有分享，其历史应与聚合发布分开。
	OwnIndexes   []int `json:"ownIndexes,omitempty"`
	HistorySaved bool  `json:"historySaved,omitempty"`
}

type EpisodeFillRecord struct {
	Job               EpisodeFillJob
	Target            EpisodeFillTarget
	NumberingRevision int64
	LibraryScope      string
	Fingerprint       string
	Dispatches        []EpisodeFillDispatch
	Revision          int64 `json:"-"`
}
