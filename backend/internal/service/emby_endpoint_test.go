package service

import (
	"context"
	"testing"

	"strm115/backend/internal/model"
)

func TestUserPlaybackSessionsWithoutEmbyService(t *testing.T) {
	ctx := context.Background()
	store := &memoryUserPlaybackStore{}
	slots, err := NewUserPlayback(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := slots.Acquire(ctx, model.MemberPlayback{UserID: "profile", ServerID: "server", EmbyID: "user"}, PoolRequest{Session: "session", Item: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	s := &MemberPlaybackService{UserPlayback: slots}
	sessions := s.UserPlaybackSessions()
	if len(sessions) != 1 || sessions[0].ActorServerID != "" || sessions[0].ActorServerName != "" {
		t.Fatalf("缺少 Emby 服务时会话摘要异常: %#v", sessions)
	}
	if got := (&MemberPlaybackService{}).UserPlaybackSessions(); got == nil || len(got) != 0 {
		t.Fatalf("空播放服务未返回空会话列表: %#v", got)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestEndpointHelpersWithoutEmbyService(t *testing.T) {
	s := &MemberPlaybackService{}
	if got := s.endpoint("http://missing"); got.ServerID != "" {
		t.Fatalf("未绑定 Emby 时端点不应有效: %#v", got)
	}
	if got := s.bindingEndpoint(EmbyConfig{ServerID: "main"}, "side"); got.ServerID != "" {
		t.Fatalf("未绑定副服时绑定端点不应有效: %#v", got)
	}
	if s.endpointCurrent(playbackEndpoint{EmbyConfig: EmbyConfig{ServerID: "main"}}) {
		t.Fatal("未绑定 Emby 时端点不应视为当前")
	}
}
