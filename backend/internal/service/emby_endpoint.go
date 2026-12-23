package service

import (
	"context"
	"errors"
	"strings"

	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
)

var ErrSecondaryBindingRequired = errors.New("此副 Emby 仅限已关联用户播放或下载")

// 极简测试服务可以没有 Emby 或副服管理器，调用方按空配置处理。
func (s *MemberPlaybackService) secondaryDirectory() *SecondaryEmbyService {
	if s == nil || s.emby == nil {
		return nil
	}
	return s.emby.secondaryDirectory()
}

// 实际账号所属的连接与提供网盘、设备配额的成员始终分开解析。
type playbackEndpoint struct {
	EmbyConfig
	secondary *secondaryInstance
}

func (s *MemberPlaybackService) endpoint(server string) playbackEndpoint {
	if strings.HasPrefix(server, "secondary:") {
		if x := s.secondaryDirectory().byRoute(server); x != nil {
			return playbackEndpoint{x.config(), x}
		}
		return playbackEndpoint{}
	}
	c := s.emby.snapshot()
	if c.URL != server {
		return playbackEndpoint{}
	}
	return playbackEndpoint{EmbyConfig: c}
}

func (s *MemberPlaybackService) bindingEndpoint(primary EmbyConfig, servers ...string) EmbyConfig {
	if s.emby == nil {
		return EmbyConfig{}
	}
	if len(servers) == 0 || servers[0] == "" || servers[0] == primary.ServerID {
		return primary
	}
	if x := s.secondaryDirectory().byServer(servers[0]); x != nil {
		return x.config()
	}
	return EmbyConfig{}
}

func (s *MemberPlaybackService) endpointCurrent(c playbackEndpoint) bool {
	if s.emby == nil || c.ServerID == "" {
		return false
	}
	if c.secondary != nil {
		return s.secondaryDirectory().byServer(c.ServerID) == c.secondary
	}
	p := s.emby.snapshot()
	return p.ServerID == c.ServerID && p.URL == c.URL && p.APIKey == c.APIKey
}

func (s *MemberPlaybackService) secondaryUser(ctx context.Context, c playbackEndpoint, id string) (emby.ManagedUser, error) {
	if !s.endpointCurrent(c) || id == "" || s.NewEmby == nil {
		return emby.ManagedUser{}, ErrAccountChanged
	}
	remote, err := s.NewEmby(c.URL, c.APIKey).ManagedUser(ctx, id)
	if err != nil {
		return remote, ErrPlaybackIdentityUnavailable
	}
	if remote.ID != id || remote.Policy["IsDisabled"] == true || reservedEmbyName(remote.Name) {
		return remote, ErrLogin
	}
	return remote, nil
}

func (x *secondaryInstance) transient(id string) model.MemberPlayback {
	return model.MemberPlayback{ServerID: x.ServerID, EmbyID: id, UserID: embyProfileID(x.ServerID, id), EmbyURL: x.URL, Source: x.DefaultSource, Provisioned: true, Stage: "ready"}
}

// 管理会话按主成员聚合，同时标明实际发起播放的副服，避免同名条目混淆。
type UserPlaybackSessionView struct {
	model.UserPlaybackLease
	ActorServerName string `json:"actorServerName,omitempty"`
}

func (s *MemberPlaybackService) UserPlaybackSessions() []UserPlaybackSessionView {
	if s == nil || s.UserPlayback == nil {
		return []UserPlaybackSessionView{}
	}
	leases := s.UserPlayback.List()
	secondaries := s.secondaryDirectory()
	out := make([]UserPlaybackSessionView, 0, len(leases))
	for _, l := range leases {
		v := UserPlaybackSessionView{UserPlaybackLease: l}
		if x := secondaries.byServer(actorServer(l)); x != nil {
			v.ActorServerID, v.ActorServerName = x.ServerID, x.Name
		}
		out = append(out, v)
	}
	return out
}
