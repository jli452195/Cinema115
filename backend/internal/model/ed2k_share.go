package model

import (
	"encoding/json"
	"time"
)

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
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Link     string          `json:"-"`
	Size     int64           `json:"size"`
	Progress int             `json:"progress"`
	Status   string          `json:"status"`
	Stage    string          `json:"stage,omitempty"`
	Message  string          `json:"message,omitempty"`
	Private  json.RawMessage `json:"-"`
}
