package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
)

func TestTelegramED2KShareRejectsChangedGenerationSettings(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := storage.Open(ctx, filepath.Join(root, "share.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	accounts, cfg := cloudWorkflowAccounts(t)
	settings := &AutomationStore{root: root, value: AutomationSettings{AccountID: cfg.AccountID, Generation: GenerateInput{BaseURL: "https://example.test", OutputDir: "strm"}}}
	svc := NewED2KShareService(store, accounts, nil, nil, nil, &ShareTasks{Settings: settings}, nil)
	target, err := svc.BotTarget()
	if err != nil {
		t.Fatal(err)
	}
	input := ED2KShareInput{RequestID: "request-telegram", Links: []string{"ed2k://|file|episode.mkv|2097152|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|/"}, BotTarget: &target, Telegram: &model.ED2KShareTelegram{BotID: "123", ChatID: 42, MessageID: 7}}
	settings.value.Generation.MinSizeMB = 1
	if _, err = svc.Submit(ctx, input); err == nil {
		t.Fatal("沿用了已变化的分享设置")
	}
	target, err = svc.BotTarget()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Submit(ctx, input); err != nil {
		t.Fatal(err)
	}
}

func TestED2KShareSubmissionAndPartialSelection(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := storage.Open(ctx, filepath.Join(root, "cinema115.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	accounts, cfg := cloudWorkflowAccounts(t)
	settings := &AutomationStore{root: root, value: AutomationSettings{
		AccountID:  cfg.AccountID,
		Generation: GenerateInput{BaseURL: "https://example.test", OutputDir: "strm/分享", MinSizeMB: 1},
	}}
	svc := NewED2KShareService(store, accounts, nil, nil, nil, &ShareTasks{Settings: settings}, nil)
	svc.DownloadSettings = &CloudDownloadSettings{value: cloudDownloadDocument{CloudDownloadConfig: cfg}}
	links := []string{
		"ed2k://|file|first.mkv|2097152|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|/",
		"ed2k://|file|second.mkv|2097152|bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb|/",
	}
	tooSmall := ED2KShareInput{RequestID: "request-too-small", Links: []string{"ed2k://|file|small.mkv|10|cccccccccccccccccccccccccccccccc|/"}}
	if _, err := svc.Submit(ctx, tooSmall); !errors.Is(err, ErrGenerationInput) {
		t.Fatalf("入队前应拦截体积不合配置的文件: %v", err)
	}
	input := ED2KShareInput{RequestID: "request-original", Links: links}
	task, err := svc.Submit(ctx, input)
	if err != nil || task.Total != 2 || task.Status != "queued" || task.OutputDir != "strm/分享" {
		t.Fatalf("原批次: %+v, %v", task, err)
	}
	repeated, err := svc.Submit(ctx, input)
	if err != nil || repeated.ID != task.ID {
		t.Fatalf("相同请求应返回原批次: %+v, %v", repeated, err)
	}
	changed := input
	changed.Links = append(append([]string(nil), links...), links[0])
	if _, err := svc.Submit(ctx, changed); !errors.Is(err, storage.ErrED2KShareRequestConflict) {
		t.Fatalf("原请求编号不能接受变化的提交: %v", err)
	}
	batch, err := store.GetED2KShareBatch(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var layout ed2kShareBatchState
	if err := readED2KSharePrivate(batch.Private, &layout); err != nil || layout.Layout != ed2kShareFlatLayout || layout.StagingParentCID != cfg.TargetCID {
		t.Fatalf("多条应固定提交时的暂存设置：%+v，%v", layout, err)
	}
	batch.Status, batch.Stage = "preparing", "prepare"
	batch.Items[0].Status, batch.Items[1].Status = "ready", "failed"
	revision, err := store.SaveED2KShareBatch(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishReady(ctx, task.ID, task.Revision); !errors.Is(err, ErrED2KShareConflict) {
		t.Fatalf("旧修订号不能提交部分发布: %v", err)
	}
	account, err := accounts.Get(cfg.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Update(account.ID, account.Revision, "新的账号显示名称", nil); err != nil {
		t.Fatal(err)
	}
	selected, err := svc.PublishReady(ctx, task.ID, revision)
	if err != nil || selected.Status != "publishing" || selected.ReadyCount != 1 || selected.ExcludedCount != 1 || selected.CanPublishReady {
		t.Fatalf("部分发布应固定同一批的就绪范围，且显示名称不影响原凭据: %+v, %v", selected, err)
	}
	if _, err := svc.PublishReady(ctx, task.ID, selected.Revision); !errors.Is(err, ErrED2KShareConflict) {
		t.Fatalf("批次已封存，不能重复选择: %v", err)
	}
}

func TestED2KShareOnlyMultipleFilesRequireStaging(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := storage.Open(ctx, filepath.Join(root, "cinema115.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	accounts, cfg := cloudWorkflowAccounts(t)
	settings := &AutomationStore{root: root, value: AutomationSettings{
		AccountID: cfg.AccountID, Generation: GenerateInput{BaseURL: "https://example.test", OutputDir: "strm"},
	}}
	svc := NewED2KShareService(store, accounts, nil, nil, nil, &ShareTasks{Settings: settings}, nil)
	first := "ed2k://|file|episode.mkv|2097152|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|/"
	second := "ed2k://|file|next.mkv|2097152|bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb|/"
	task, err := svc.Submit(ctx, ED2KShareInput{RequestID: "request-single", Links: []string{first, first}})
	if err != nil || task.Total != 1 {
		t.Fatalf("去重后单条应可直接提交：%+v，%v", task, err)
	}
	batch, err := store.GetED2KShareBatch(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var state ed2kShareBatchState
	if err := readED2KSharePrivate(batch.Private, &state); err != nil || state.Layout != ed2kShareFlatLayout || state.StagingParentCID != "" {
		t.Fatalf("单条应固定直接离线布局：%+v，%v", state, err)
	}
	if _, err := svc.Submit(ctx, ED2KShareInput{RequestID: "request-multiple", Links: []string{first, second}}); !errors.Is(err, ErrED2KShareNotReady) {
		t.Fatalf("多条缺少配置时必须停止：%v", err)
	}
	svc.DownloadSettings = &CloudDownloadSettings{value: cloudDownloadDocument{CloudDownloadConfig: cfg}}
	collision := "ed2k://|file|EPISODE.MKV|2097153|bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb|/"
	if _, err := svc.Submit(ctx, ED2KShareInput{RequestID: "request-collision", Links: []string{first, collision}}); !errors.Is(err, ErrGenerationInput) {
		t.Fatalf("同名不同哈希需要在入队前拦截：%v", err)
	}
}
