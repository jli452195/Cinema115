package model

import (
	"encoding/json"
	"time"
)

const ED2KShareNotificationPrefix = "ed2k-share:"

// ED2KShareTelegram 记录批次来源，仅保存在恢复检查点和通知队列。
type ED2KShareTelegram struct {
	BotID     string `json:"botId"`
	ChatID    int64  `json:"chatId"`
	MessageID int64  `json:"messageId"`
	ThreadID  int64  `json:"threadId,omitempty"`
}

// ED2KShareBatch 保存批次进度，以及启动时固定的账号和输出设置。
type ED2KShareBatch struct {
	ID              string          `json:"id"`
	RequestID       string          `json:"-"`
	Fingerprint     string          `json:"-"`
	AccountID       string          `json:"-"`
	UID             string          `json:"-"`
	AccountRevision uint64          `json:"-"`
	Revision        int64           `json:"-"`
	Status          string          `json:"status"`
	Stage           string          `json:"stage,omitempty"`
	Message         string          `json:"message,omitempty"`
	ShareURL        string          `json:"shareUrl,omitempty"`
	OutputDir       string          `json:"outputDir,omitempty"`
	Written         int             `json:"written"`
	Finished        bool            `json:"finished"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
	NextRunAt       time.Time       `json:"-"`
	Items           []ED2KShareItem `json:"items"`
	Settings        json.RawMessage `json:"-"`
	Private         json.RawMessage `json:"-"`
}

// ED2KShareItem 的输入链接和内部动作只用于恢复批次。
type ED2KShareItem struct {
	RelayJobID string            `json:"relayJobId,omitempty"`
	Blocker    *ED2KRelayBlocker `json:"blocker,omitempty"`
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Link       string            `json:"-"`
	Size       int64             `json:"size"`
	Progress   int               `json:"progress"`
	Status     string            `json:"status"`
	Stage      string            `json:"stage,omitempty"`
	Message    string            `json:"message,omitempty"`
	Private    json.RawMessage   `json:"-"`
}
