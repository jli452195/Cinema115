package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/model"
	"strm115/backend/internal/service"
)

type ed2kShareSubmitterFunc func(context.Context, service.ED2KShareInput) (service.ED2KShareTask, error)

func (f ed2kShareSubmitterFunc) Submit(ctx context.Context, input service.ED2KShareInput) (service.ED2KShareTask, error) {
	return f(ctx, input)
}

func TestTelegramED2KShareSelectionAndReplayKeepOriginalMessage(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.Token = "123:original"
	target := service.ED2KShareBotTarget{AccountID: "primary", OutputDir: "ed2k/shares", StagingCID: "44", StagingPath: "/暂存"}
	b.ED2KShareTarget = func() (service.ED2KShareBotTarget, error) { return target, nil }
	ctx := context.Background()
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	submissions := 0
	b.ED2KShare = ed2kShareSubmitterFunc(func(_ context.Context, in service.ED2KShareInput) (service.ED2KShareTask, error) {
		submissions++
		if in.RequestID != ed2kShareRequestID("123", 10) || len(in.Links) != 1 || in.Links[0] != botED2KLink || in.OutputDir != "" ||
			in.BotTarget == nil || *in.BotTarget != target || in.Telegram == nil ||
			*in.Telegram != (model.ED2KShareTelegram{BotID: "123", ChatID: 42, MessageID: 110, ThreadID: 88}) {
			t.Fatalf("提交未保留原消息和目标快照：%+v", in)
		}
		if submissions == 1 {
			cancel()
		}
		return service.ED2KShareTask{ID: "share-batch", Total: 1}, nil
	})
	now := time.Now()
	state := enqueueResourceSelection(t, b, now)
	choiceIndex := -1
	for i, choice := range state.ResourceSelections[0].Choices {
		if choice.Kind == ed2kShareMode {
			choiceIndex = i
		}
	}
	if choiceIndex < 0 || len(state.ResourceSelections[0].Choices) != 3 {
		t.Fatalf("纯 ED2K 应提供三个已分配的用途：%+v", state.ResourceSelections[0].Choices)
	}
	choice := resourceTestCallback(10, 7, 500, strconv.Itoa(choiceIndex))
	b.enqueueUpdates(ctx, &state, []telegramUpdate{{ID: 20, CallbackQuery: choice}}, now)
	if len(state.Queue) != 1 || !b.startReadyBatch(&state, now) || state.Batch.Mode != ed2kShareMode || state.Pending != nil {
		t.Fatalf("Bot 应把整个选定批次直接交给提交适配器：%+v", state)
	}
	if err := b.save(state); err != nil {
		t.Fatal(err)
	}
	if err := b.processBatchLink(interrupted, &state); !errors.Is(err, context.Canceled) {
		t.Fatalf("进程取消应保留请求以便恢复：%v", err)
	}
	state = readED2KSTRMBotState(t, b.StatePath)
	b.Token = "123:rotated"
	if err := b.processBatchLink(ctx, &state); err != nil || submissions != 2 || state.Pending == nil ||
		!strings.Contains(state.Pending.Text, "share-batch") || state.Batch.Next != 1 {
		t.Fatalf("应使用原请求号恢复提交并记录原批次回执：%v, %+v", err, state)
	}
}

func TestTelegramED2KShareCommandRejectsOversizeTXTAndStaleTarget(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	target := service.ED2KShareBotTarget{AccountID: "primary", OutputDir: "ed2k/shares"}
	b.ED2KShareTarget = func() (service.ED2KShareBotTarget, error) { return target, nil }
	b.ED2KShare = ed2kShareSubmitterFunc(func(context.Context, service.ED2KShareInput) (service.ED2KShareTask, error) {
		t.Fatal("超限、混合资源或目录变化时不得提交")
		return service.ED2KShareTask{}, nil
	})
	ctx, now := context.Background(), time.Now()
	update := cloudUpdate(5, 42, "private", "")
	update.Message.Caption = "  /ED2KShare@CinemaBot  "
	var links strings.Builder
	for i := 0; i <= service.MaxED2KShareLinks; i++ {
		fmt.Fprintf(&links, "ed2k://|file|movie%d.mkv|123|%032x|/\n", i, i+1)
	}
	state := telegramState{}
	b.enqueueTextDocumentLinks(ctx, &state, update, links.String(), now)
	if len(state.Queue) != 0 || len(state.Replies) != 1 || !strings.Contains(state.Replies[0].Text, "请拆分") {
		t.Fatalf("TXT 通用上限不能覆盖分享批次上限：%+v", state)
	}
	state = telegramState{}
	b.enqueueTextDocumentLinks(ctx, &state, update, botED2KLink+"\n"+resourceMagnetLink, now)
	if len(state.Queue) != 0 || len(state.Replies) != 1 || !strings.Contains(state.Replies[0].Text, "请移除磁力") {
		t.Fatalf("显式分享命令应拒绝混入的磁力：%+v", state)
	}
	state = telegramState{}
	b.enqueueTextDocumentLinks(ctx, &state, update, botED2KLink, now)
	if len(state.Queue) != 1 || state.Queue[0].Mode != ed2kShareMode || !b.startReadyBatch(&state, now) {
		t.Fatalf("TXT 说明中的显式命令应唯一选中分享用途：%+v", state)
	}
	target.OutputDir = "changed"
	if err := b.processBatchLink(ctx, &state); err != nil || state.Pending == nil || !strings.Contains(state.Pending.Text, "已变化") {
		t.Fatalf("应在执行时复核入队目标：%v, %+v", err, state)
	}
}
