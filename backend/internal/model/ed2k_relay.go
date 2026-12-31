package model

// 只持久化身份及凭据指纹，绝不保存凭据、取链地址或上游原始响应。
type ED2KRelayBlocker struct {
	JobID               string `json:"jobId"`
	SourceModule        string `json:"sourceModule"`
	Name                string `json:"name"`
	PrimaryTargetPath   string `json:"primaryTargetPath"`
	ExecutorAccountName string `json:"executorAccountName,omitempty"`
	Message             string `json:"message"`
	CanDismiss          bool   `json:"canDismiss"`
}

type ED2KRelayAttempt struct {
	RelayGrant              uint64   `json:"relayGrant,omitempty"`
	QuotaPending            bool     `json:"quotaPending,omitempty"`
	QuotaDebited            bool     `json:"quotaDebited,omitempty"`
	NoPrimaryFallback       bool     `json:"noPrimaryFallback,omitempty"`
	MissingTaskChecks       int      `json:"missingTaskChecks,omitempty"`
	AbandonRequested        bool     `json:"abandonRequested,omitempty"`
	AbandonCleanup          bool     `json:"abandonCleanup,omitempty"`
	VerifyChecks            int      `json:"verifyChecks,omitempty"`
	WaitPolls               int      `json:"waitPolls,omitempty"`
	AttemptSeq              int      `json:"attemptSeq"`
	ExecutorKind            string   `json:"executorKind"`
	ExecutorAccountID       string   `json:"executorAccountId"`
	ExecutorUID             string   `json:"executorUid"`
	ExecutorRevision        uint64   `json:"executorRevision"`
	ExecutorCredentialScope string   `json:"executorCredentialScope"`
	TempDirGroupID          string   `json:"tempDirGroupId,omitempty"`
	TempDirName             string   `json:"tempDirName,omitempty"`
	TempDirCID              string   `json:"tempDirCid,omitempty"`
	TempFileID              string   `json:"tempFileId,omitempty"`
	TempPickCode            string   `json:"tempPickCode,omitempty"`
	TriedUIDs               []string `json:"triedUids,omitempty"`
	ExpectedSHA1            string   `json:"expectedSha1,omitempty"`
	MatchedBySHA1           bool     `json:"matchedBySha1,omitempty"`
	FreshDirectory          bool     `json:"freshDirectory,omitempty"`
	TargetWasEmpty          bool     `json:"targetWasEmpty,omitempty"`
	TargetNameAbsent        bool     `json:"targetNameAbsent,omitempty"`
	OfflineName             string   `json:"offlineName,omitempty"`
	TaskStrippedSpaces      bool     `json:"taskStrippedSpaces,omitempty"`
	ResultID                string   `json:"resultId,omitempty"`
	ReceiptID               string   `json:"receiptId,omitempty"`
	ReceiptPickCode         string   `json:"receiptPickCode,omitempty"`
	TaskRemoved             bool     `json:"taskRemoved,omitempty"`
	DeletePending           bool     `json:"deletePending,omitempty"`
}

type ED2KRelayJob struct {
	InitialPolicy          string             `json:"-"`
	ExpectedSHA1           string             `json:"-"`
	CreatedAt              int64              `json:"createdAt"`
	UpdatedAt              int64              `json:"updatedAt"`
	ID                     string             `json:"id"`
	SourceModule           string             `json:"sourceModule"`
	RequestKey             string             `json:"-"`
	ResourceKey            string             `json:"resourceKey"`
	ED2KHash               string             `json:"ed2kHash"`
	Size                   int64              `json:"size"`
	Name                   string             `json:"name"`
	RawURL                 string             `json:"-"`
	PrimaryAccountID       string             `json:"-"`
	PrimaryUID             string             `json:"-"`
	PrimaryCredentialScope string             `json:"-"`
	PrimaryTargetCID       string             `json:"primaryTargetCid"`
	PrimaryTargetPath      string             `json:"primaryTargetPath"`
	Status                 string             `json:"status"`
	Stage                  string             `json:"stage"`
	Message                string             `json:"message"`
	Attempts               int                `json:"attempts"`
	NextRunAt              int64              `json:"nextRunAt"`
	Revision               int64              `json:"revision"`
	Attempt                ED2KRelayAttempt   `json:"-"`
	DeliveredFileID        string             `json:"deliveredFileId"`
	DeliveredPickCode      string             `json:"-"`
	DeliveredSHA1          string             `json:"deliveredSha1"`
	DeliveredName          string             `json:"deliveredName"`
	DeliveredParentCID     string             `json:"deliveredParentCid"`
	CleanupState           string             `json:"cleanupState"`
	CleanupMessage         string             `json:"cleanupMessage"`
	CleanupNextAt          int64              `json:"cleanupNextAt"`
	Cleanup                []ED2KRelayAttempt `json:"-"`
	TempDirGroupID         string             `json:"-"`
}

// ED2KRelayDir 表示管理员共享小号根目录 CID 0 下供多条中转任务共用的短名临时目录。
type ED2KRelayDir struct {
	ID              string
	AccountID       string
	UID             string
	Revision        uint64
	CredentialScope string
	DirCID          string
	DirName         string
	State           string // creating / open / closing / closed
	CleanupState    string // none / pending / attention / done
	CleanupMessage  string
	CleanupNextAt   int64
	TasksRemoved    bool
	DeletePending   bool
	Version         int64
	CreatedAt       int64
	UpdatedAt       int64
}

// 历史记录即便没有排入清理队列，也可能仍持有小号专属目录。
func (j ED2KRelayJob) HasRelayCleanup() bool {
	if j.CleanupState != "done" && j.Attempt.ExecutorKind == "pool" && j.Attempt.TempDirCID != "" {
		return true
	}
	for _, a := range j.Cleanup {
		if a.ExecutorKind == "pool" && a.TempDirCID != "" {
			return true
		}
	}
	return false
}

// 已知未发出或明确拒绝的尝试不占用资源锁。写入结果未知时只能核对原任务。
func (j ED2KRelayJob) PendingWrite() bool {
	switch j.Status {
	case "queued", "running":
		return true
	case "attention":
		switch j.Stage {
		case "relay_submit", "relay_wait", "primary_submit", "primary_wait", "instant_upload", "primary_verify":
			return true
		}
	}
	return false
}
