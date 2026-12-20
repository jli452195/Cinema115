package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"strm115/backend/internal/client/p115"
)

// CloudDownloadBatchSize 是本项目单次提交分组上限。
const CloudDownloadBatchSize = 100

type CloudDownloadBatchEvent struct {
	Relayed          bool   `json:"relayed,omitempty"`
	RelayJobID       string `json:"relayJobId,omitempty"`
	Type             string `json:"type"`
	Index            int    `json:"index"`
	Total            int    `json:"total"`
	Accepted         bool   `json:"accepted,omitempty"`
	OutcomeUncertain bool   `json:"outcomeUncertain,omitempty"`
	Error            string `json:"error,omitempty"`
	Stopped          bool   `json:"stopped,omitempty"`
}

// CloudDownloadBatchExecution 由网页和 Bot 共用，凭据仅固定在内存中。
type CloudDownloadBatchExecution interface {
	Run(context.Context, func(CloudDownloadBatchEvent) error) error
	SubmitChunk(context.Context, int) ([]CloudDownloadBatchEvent, bool)
}

type cloudDownloadBatch struct {
	relay                          *ED2KRelayService
	key, targetPath, initialPolicy string
	service                        *CloudDownloadService
	targetCID                      string
	account                        P115Account
	urls                           []string
	resources                      []p115.CloudResource
}

func (s *CloudDownloadService) PrepareBatch(config CloudDownloadConfig, urls []string) (CloudDownloadBatchExecution, error) {
	return s.PrepareBatchWithKey(config, urls, "")
}

func (s *CloudDownloadService) PrepareBatchWithKey(config CloudDownloadConfig, urls []string, key string) (CloudDownloadBatchExecution, error) {
	batch, err := s.prepareBatch(config, urls, "")
	if err != nil {
		return nil, err
	}
	if s.Relay != nil {
		if key == "" {
			key, err = organizeToken()
			if err != nil {
				return nil, err
			}
		}
		if len(key) > 480 {
			return nil, generationInputError("批次编号过长")
		}
		batch.key = key
		if mode, relay := s.Relay.relayPolicy(); relay {
			batch.relay, batch.initialPolicy = s.Relay, mode
		}
	}
	return batch, nil
}

func (s *CloudDownloadService) prepareBatch(config CloudDownloadConfig, urls []string, expectedScope string) (*cloudDownloadBatch, error) {
	if len(urls) == 0 {
		return nil, generationInputError("请至少选择一条云下载链接")
	}
	account, err := s.snapshot(config)
	if err != nil {
		return nil, err
	}
	if expectedScope != "" && expectedScope != ed2kCredentialScope(account) {
		return nil, ErrCloudTargetChanged
	}
	batch := &cloudDownloadBatch{targetPath: strings.TrimSpace(config.TargetPath), service: s, targetCID: strings.TrimSpace(config.TargetCID), account: account, urls: make([]string, 0, len(urls)), resources: make([]p115.CloudResource, 0, len(urls))}
	seen := make(map[p115.CloudResource]bool, len(urls))
	// 整批在写入前验证。拒绝重复输入以保留原链接与回执索引的对应关系。
	for i, raw := range urls {
		resource, err := p115.ParseCloudResource(raw)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条云下载链接: %w", i+1, err)
		}
		if seen[resource] {
			return nil, generationInputError("批量云下载包含重复资源，请去重后提交")
		}
		seen[resource] = true
		batch.urls = append(batch.urls, strings.TrimSpace(raw))
		batch.resources = append(batch.resources, resource)
	}
	return batch, nil
}

// Run 每次发送一个分组，开始事件全部发出后才向 115 写入该组。
func (b *cloudDownloadBatch) Run(ctx context.Context, emit func(CloudDownloadBatchEvent) error) error {
	total := len(b.urls)
	if err := emit(CloudDownloadBatchEvent{Type: "ready", Total: total}); err != nil {
		return err
	}
	stopped := false
	for start := 0; start < total; start += CloudDownloadBatchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		for index := start; index < min(start+CloudDownloadBatchSize, total); index++ {
			if err := emit(CloudDownloadBatchEvent{Type: "start", Index: index, Total: total}); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		events, stop := b.SubmitChunk(ctx, start)
		for _, event := range events {
			if err := emit(event); err != nil {
				return err
			}
		}
		if stop {
			stopped = true
			break
		}
	}
	return emit(CloudDownloadBatchEvent{Type: "done", Total: total, Stopped: stopped})
}

func (b *cloudDownloadBatch) SubmitChunk(ctx context.Context, start int) ([]CloudDownloadBatchEvent, bool) {
	if start < 0 || start >= len(b.urls) {
		return nil, true
	}
	ctx, cancel := context.WithTimeout(ctx, CloudDownloadTimeout)
	defer cancel()
	end := min(start+CloudDownloadBatchSize, len(b.urls))
	if b.relay == nil && b.key == "" {
		return b.submitDirectChunk(ctx, start, end)
	}
	// 保留直提分组，回执再按原始索引合并，不能用上游返回顺序推断对应关系。
	out := make([]CloudDownloadBatchEvent, end-start)
	direct := *b
	direct.urls, direct.resources = nil, nil
	var indexes []int
	for i := start; i < end; i++ {
		event := &out[i-start]
		*event = CloudDownloadBatchEvent{Type: "result", Index: i, Total: len(b.urls)}
		prev, err := b.service.Relay.existingCloud(ctx, fmt.Sprintf("%s:%d", b.key, i), b.urls[i], b.account, b.targetCID)
		if err != nil {
			event.Error, event.OutcomeUncertain = CloudDownloadErrorMessage(err), CloudDownloadUncertain(err)
			continue
		}
		if prev != nil {
			event.Accepted, event.Relayed, event.RelayJobID = true, true, prev.ID
			continue
		}
		if b.relay == nil || !CanRelayED2K(b.urls[i]) {
			if err := b.service.checkDirectRelay(ctx, b.account, b.targetCID, b.urls[i], b.resources[i]); err != nil {
				event.Error = CloudDownloadErrorMessage(err)
				continue
			}
			indexes = append(indexes, i)
			direct.urls = append(direct.urls, b.urls[i])
			direct.resources = append(direct.resources, b.resources[i])
			continue
		}
		j, err := b.submitRelay(ctx, i)
		if err != nil {
			event.OutcomeUncertain = CloudDownloadUncertain(err)
			event.Error = "中转入队失败，请核对账号、目录和请求编号"
			continue
		}
		event.Accepted, event.Relayed, event.RelayJobID = true, true, j
	}
	if len(indexes) == 0 {
		return out, false
	}
	results, stop := direct.submitDirectChunk(ctx, 0, len(indexes))
	for k, result := range results {
		result.Index, result.Total = indexes[k], len(b.urls)
		out[result.Index-start] = result
	}
	return out, stop
}

func (b *cloudDownloadBatch) submitRelay(ctx context.Context, i int) (string, error) {
	j, err := b.relay.Submit(ctx, ED2KRelayInput{InitialPolicy: b.initialPolicy, SourceModule: "cloud_download", RequestKey: fmt.Sprintf("%s:%d", b.key, i), RawURL: b.urls[i], PrimaryAccountID: b.account.ID, PrimaryRevision: b.account.Revision, PrimaryTargetCID: b.targetCID, PrimaryTargetPath: b.targetPath})
	return j.ID, err
}

func (b *cloudDownloadBatch) submitDirectChunk(ctx context.Context, start, end int) ([]CloudDownloadBatchEvent, bool) {
	resources := b.resources[start:end]
	events := make([]CloudDownloadBatchEvent, len(resources))
	for i := range events {
		events[i] = CloudDownloadBatchEvent{Type: "result", Index: start + i, Total: len(b.urls)}
	}
	release, err := b.service.acquireDirectResources(ctx, b.account, resources)
	if err != nil {
		return reportCloudChunkError(events, err)
	}
	defer release()
	for i, resource := range resources {
		if err := b.service.checkDirectRelay(ctx, b.account, b.targetCID, b.urls[start+i], resource); err != nil {
			return reportCloudChunkError(events, err)
		}
	}
	if len(resources) == 1 {
		if err := b.service.addDirectURL(ctx, b.account, b.urls[start], b.targetCID); err != nil {
			return reportCloudChunkError(events, err)
		}
		events[0].Accepted = true
		return events, false
	}
	receipts, err := b.service.Client.AddURLs(ctx, b.account.Cookie, b.urls[start:end], b.targetCID)
	if err != nil {
		b.service.Accounts.recordPrimarySubmission(b.account, 0, err)
		return reportCloudChunkError(events, directCloudSubmitError(err))
	}
	stop := applyCloudChunkReceipts(events, resources, receipts)
	var accepted int64
	for _, event := range events {
		if event.Accepted {
			accepted++
		}
	}
	for _, r := range receipts {
		if r.Rejected && !r.Confirmed && errors.Is(r.RejectionCause, p115.ErrCloudQuotaExhausted) && cloudChunkReceiptIndex(resources, r) >= 0 {
			err = p115.ErrCloudQuotaExhausted
			break
		}
	}
	b.service.Accounts.recordPrimarySubmission(b.account, accepted, err)
	return events, stop
}

func reportCloudChunkError(events []CloudDownloadBatchEvent, err error) ([]CloudDownloadBatchEvent, bool) {
	uncertain := CloudDownloadUncertain(err)
	for i := range events {
		events[i].OutcomeUncertain = uncertain
		events[i].Error = CloudDownloadErrorMessage(err)
	}
	var upstream *p115.HTTPError
	var deferred *p115.CloudRequestDeferredError
	if uncertain || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrGenerationInput) ||
		errors.Is(err, p115.ErrCloudSubmissionRejected) || errors.As(err, &deferred) {
		return events, true
	}
	if errors.As(err, &upstream) {
		switch upstream.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusTooManyRequests:
			return events, true
		}
	}
	return events, false
}

func applyCloudChunkReceipts(events []CloudDownloadBatchEvent, resources []p115.CloudResource, receipts []p115.CloudURLAddResult) bool {
	const rejected = "115 拒绝提交该链接"
	seen := make([]bool, len(events))
	for _, receipt := range receipts {
		i := cloudChunkReceiptIndex(resources, receipt)
		if i < 0 {
			continue
		}
		if seen[i] && events[i].Accepted == receipt.Rejected {
			events[i].OutcomeUncertain = true
		}
		seen[i] = true
		events[i].Accepted = !receipt.Rejected
		if receipt.Rejected {
			events[i].Error = rejected
		} else {
			events[i].Error = ""
		}
	}
	stopped := false
	for i := range events {
		if !seen[i] || events[i].OutcomeUncertain {
			events[i].Accepted = false
			events[i].OutcomeUncertain = true
			events[i].Error = "115 未确认该链接的提交结果"
			stopped = true
		}
	}
	return stopped
}

// 回执按实际资源匹配，返回顺序和请求数量不能作为提交成功依据。
func cloudChunkReceiptIndex(resources []p115.CloudResource, receipt p115.CloudURLAddResult) int {
	fromURL := strings.TrimSpace(receipt.URL) != ""
	fromHash := strings.TrimSpace(receipt.InfoHash) != ""
	if !fromHash && (!fromURL || !receipt.Rejected && !receipt.Confirmed) {
		return -1
	}
	var resource p115.CloudResource
	if fromURL {
		var err error
		resource, err = p115.ParseCloudResource(receipt.URL)
		if err != nil {
			return -1
		}
	}
	match := -1
	for i, submitted := range resources {
		if fromURL && resource != submitted || fromHash && !submitted.MatchesTaskHash(receipt.InfoHash) {
			continue
		}
		if match >= 0 {
			return -1
		}
		match = i
	}
	return match
}

// 仅将中转项的原始序号交给 Bot 写前保存，不保留链接或凭据。
func (b *cloudDownloadBatch) RelayIndexes(start, end int) []int {
	var indexes []int
	if b.relay != nil {
		for i := start; i < end; i++ {
			if CanRelayED2K(b.urls[i]) {
				indexes = append(indexes, i)
			}
		}
	}
	return indexes
}

// 重启只查询本地已入队的回执，绝不替丢失凭据快照的批次发起新写入。
func (s *CloudDownloadService) CloudRelayReceipt(ctx context.Context, cfg CloudDownloadConfig, key string, index int) string {
	if s.Relay == nil {
		return ""
	}
	j, err := s.Relay.store.ED2KRelayByRequest(ctx, DirectLinkKey("ed2k-relay", fmt.Sprintf("%s:%d", key, index)))
	if err != nil || j.SourceModule != "cloud_download" || j.PrimaryAccountID != cfg.AccountID || j.PrimaryTargetCID != cfg.TargetCID || j.PrimaryTargetPath != cfg.TargetPath {
		return ""
	}
	return j.ID
}
