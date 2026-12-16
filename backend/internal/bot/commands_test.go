package bot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"strm115/backend/internal/service"
)

func isMenuRequest(r *http.Request) bool {
	return strings.HasSuffix(r.URL.Path, "/setMyCommands") || strings.HasSuffix(r.URL.Path, "/deleteMyCommands")
}

// 旧的业务流程测试只统计实际消息和轮询，菜单请求单独验证。
func withCommandMenus(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isMenuRequest(r) {
			w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		next(w, r)
	}
}

func TestTelegramCommandMenuRunScopesDeduplicationAndFailure(t *testing.T) {
	b, _ := newResourceSelectionTestBot(t)
	b.Logs = &service.GenerationLogs{}
	run := func(fail bool, want []string) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var methods []string
		var commands []string
		var polled bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isMenuRequest(r) {
				if len(methods) == 0 {
					data, err := os.ReadFile(b.StatePath)
					var saved telegramState
					if err != nil || json.Unmarshal(data, &saved) != nil || saved.CommandMenuHash != "" {
						t.Error("发起远端请求前未持久清除旧指纹")
					}
				}
				var menu commandMenu
				if err := json.NewDecoder(r.Body).Decode(&menu); err != nil {
					t.Error(err)
				}
				methods = append(methods, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]+"/"+menu.Scope.Type)
				if fail && len(methods) == 2 {
					http.Error(w, "Cookie=private "+b.Token, 502)
					return
				}
				if menu.Scope.Type == "all_private_chats" {
					for _, cmd := range menu.Commands {
						commands = append(commands, cmd.Command)
					}
				} else if menu.Scope.Type == "all_group_chats" && b.groupShare() && (len(menu.Commands) != 2 || menu.Commands[0].Command != "help" || menu.Commands[1].Command != "status") {
					t.Error("群聊菜单越权")
				}
				w.Write([]byte(`{"ok":true,"result":true}`))
				return
			}
			if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
				t.Error("未知操作")
			}
			polled = true
			cancel()
		}))
		b.BaseURL = srv.URL
		err := b.Run(ctx)
		srv.Close()
		if err != nil || !polled || !slices.Equal(methods, want) {
			t.Fatalf("菜单请求或轮询异常 %v %v %v", methods, polled, err)
		}
		if len(want) > 0 {
			expected := []string{"start", "help", "status", "cancel"}
			if b.ShareEnabled {
				expected = append(expected, "share")
			}
			expected = append(expected, "cloud", "ed2kstrm")
			if !slices.Equal(commands, expected) {
				t.Fatalf("私聊指令 %v", commands)
			}
		}
	}
	private := "setMyCommands/all_private_chats"
	group := "setMyCommands/all_group_chats"
	clearGroup := "deleteMyCommands/all_group_chats"
	clearDefault := "deleteMyCommands/default"
	run(false, []string{private, group, clearDefault})
	hash := readED2KSTRMBotState(t, b.StatePath).CommandMenuHash
	if len(hash) != 64 {
		t.Fatal("没有保存完整指纹")
	}
	run(false, nil)
	b.ShareEnabled = false
	run(true, []string{private, clearGroup})
	if readED2KSTRMBotState(t, b.StatePath).CommandMenuHash != "" {
		t.Fatal("部分失败后残留旧指纹")
	}
	logs := b.Logs.Snapshot("WARNING")
	if len(logs) == 0 || strings.Contains(logs[0].Message, b.Token) || strings.Contains(logs[0].Message, "private") {
		t.Fatal("同步异常未脱敏")
	}
	b.ShareEnabled = true
	run(false, []string{private, group, clearDefault})
	run(false, nil)
	b.ShareEnabled = false
	run(false, []string{private, clearGroup, clearDefault})
	run(false, nil)
}

func TestTelegramRestartDropsRemovedPermissions(t *testing.T) {
	b := newBatchTestBot(t, nil)
	b.ShareEnabled = false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := cloudUpdate(12, 42, "private", "")
	u.Message.Document = &telegramTextDocument{FileName: "list.txt", FileID: "x"}
	state := telegramState{
		ChatModes:       []*chatModeLock{{ChatID: 99, Expires: time.Now().Add(time.Minute)}},
		CallbackAnswers: []*pendingCallbackAnswer{{ChatID: 99, ID: "old"}},
		Pending:         &pendingReply{ChatID: 42, Query: "follows", Text: "过期查询结果"},
		TextDocuments:   []*pendingTextDocument{{Message: *u.Message, UpdateID: 12}},
	}
	if err := b.save(state); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(withCommandMenus(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
			t.Error("发送了已撤销授权的信息或下载了旧附件")
		}
		cancel()
	}))
	defer server.Close()
	b.BaseURL = server.URL
	if err := b.Run(ctx); err != nil {
		t.Fatal(err)
	}
	saved := readED2KSTRMBotState(t, b.StatePath)
	if len(saved.ChatModes)+len(saved.CallbackAnswers)+len(saved.TextDocuments) > 0 || saved.Pending != nil {
		t.Fatal("恢复后仍残留已撤销的待处理项")
	}
}
