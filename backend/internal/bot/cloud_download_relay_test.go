package bot

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"strm115/backend/internal/service"
)

type relayBatchPreparer struct {
	cloudSubmitterStub
	keys []string
}

func (s *relayBatchPreparer) PrepareBatchWithKey(_ service.CloudDownloadConfig, _ []string, key string) (service.CloudDownloadBatchExecution, error) {
	s.keys = append(s.keys, key)
	return cloudBatchFunc(func(_ context.Context, start int) ([]service.CloudDownloadBatchEvent, bool) {
		events := acceptedCloudChunk(start, start+2)
		events[1].Relayed, events[1].RelayJobID = true, "internal-id"
		return events, false
	}), nil
}

func TestCloudDownloadRelayStableKeyAndSummary(t *testing.T) {
	stub := &relayBatchPreparer{}
	for range 2 {
		b := newBatchTestBot(t, nil)
		b.BotID, b.CloudDownloads = "bot-a", stub
		state := telegramState{Batch: &messageBatch{Mode: "cloud", UpdateID: 7, ChatID: 42, Items: []messageShare{{URL: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40)}, {URL: "ed2k://|file|file.zip|100|" + strings.Repeat("b", 32) + "|/"}}}}
		if err := b.processBatchLink(context.Background(), &state); err != nil {
			t.Fatal(err)
		}
		text := state.Pending.Text
		if !strings.Contains(text, "直提成功 1 条") || !strings.Contains(text, "ED2K 已入队小号中转 1 条") || strings.Contains(text, "internal-id") || strings.Contains(text, "ed2k://") {
			t.Fatal(text)
		}
	}
	if len(stub.keys) != 2 || stub.keys[0] != "telegram:bot-a:7" || stub.keys[0] != stub.keys[1] {
		t.Fatal(stub.keys)
	}
}

func (s *relayBatchPreparer) CloudRelayReceipt(_ context.Context, _ service.CloudDownloadConfig, key string, index int) string {
	if key == "telegram:bot-a:7" && index == 1 {
		return "original-relay-id"
	}
	return ""
}

func TestCloudDownloadRelayRestartAfterCheckpoint(t *testing.T) {
	b := newBatchTestBot(t, nil)
	b.BotID, b.CloudDownloads = "bot-a", &relayBatchPreparer{}
	state := telegramState{Batch: &messageBatch{Mode: "cloud", UpdateID: 7, ChatID: 42, Items: []messageShare{{URL: "direct-private"}, {URL: "relay-private"}}, CloudRelayIndexes: []int{1}}}
	if err := b.saveBatchCheckpoint(&state, 2, ""); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(b.StatePath)
	if err != nil || strings.Contains(string(raw), "private") {
		t.Fatal("检查点保留了已处理链接", err)
	}
	var restored telegramState
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if !b.recoverCloudRelay(context.Background(), &restored) || b.recoverCloudRelay(context.Background(), &restored) {
		t.Fatal("恢复回执应恰好记一次")
	}
	if restored.Batch.TextResult.Relayed != 1 || restored.Batch.TextResult.Uncertain != 1 || strings.Contains(restored.Pending.Text, "original-relay-id") {
		t.Fatal(restored.Pending.Text)
	}
}
