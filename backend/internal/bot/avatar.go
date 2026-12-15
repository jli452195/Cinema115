package bot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrAvatarUnavailable = errors.New("Bot 头像不可用")
var errAvatarUpstream = errors.New("获取 Telegram Bot 头像失败")

const (
	avatarCacheLimit = 64
	avatarMaxBytes   = 256 << 10
	avatarTTL        = 15 * time.Minute
	avatarMissingTTL = 5 * time.Minute
)

type avatarEntry struct {
	key         string
	storedAt    time.Time
	data        []byte
	contentType string
}

func (entry avatarEntry) result() ([]byte, string, error) {
	if len(entry.data) == 0 {
		return nil, "", ErrAvatarUnavailable
	}
	return bytes.Clone(entry.data), entry.contentType, nil
}

func (p *BotProfiles) cachedAvatar(id, key string) (avatarEntry, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	entry, ok := p.avatars[id]
	ttl := avatarTTL
	if len(entry.data) == 0 {
		ttl = avatarMissingTTL
	}
	return entry, ok && entry.key == key && time.Since(entry.storedAt) < ttl
}

func (p *BotProfiles) storeAvatar(profile BotProfile, entry avatarEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// 配置更新与失效在同一把锁内提交，迟到的下载不能恢复旧头像。
	current, err := p.getLocked(profile.ID)
	if err != nil || current.Revision != profile.Revision || current.Token != profile.Token {
		return
	}
	if p.avatars == nil {
		p.avatars = make(map[string]avatarEntry)
	}
	if _, exists := p.avatars[profile.ID]; !exists && len(p.avatars) >= avatarCacheLimit {
		var oldest string
		for id, candidate := range p.avatars {
			if oldest == "" || candidate.storedAt.Before(p.avatars[oldest].storedAt) {
				oldest = id
			}
		}
		delete(p.avatars, oldest)
	}
	entry.storedAt = time.Now()
	p.avatars[profile.ID] = entry
}

// BotAvatar 固定本次请求的身份和凭据，仅向调用方返回独立的图片副本。
func (h *Hub) BotAvatar(ctx context.Context, botID string) ([]byte, string, error) {
	if strings.TrimSpace(botID) == "" || len(botID) > 80 {
		return nil, "", ErrConfig
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	profile, err := h.profiles.Get(botID)
	if err != nil {
		return nil, "", err
	}
	if profile.Token == "" {
		return nil, "", ErrAvatarUnavailable
	}
	key := fmt.Sprintf("%s:%d:%x", botID, profile.Revision, sha256.Sum256([]byte(profile.Token)))
	if cached, ok := h.profiles.cachedAvatar(botID, key); ok {
		return cached.result()
	}
	result := h.avatarFlights.DoChan(key, func() (any, error) {
		// 首次查缓存到加入单飞之间，上一轮下载可能已经完成。
		if cached, ok := h.profiles.cachedAvatar(botID, key); ok {
			return cached, nil
		}
		// 单个卡片取消加载不影响其他等待者，共享请求另设相同的总超时。
		call, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		entry, err := h.fetchAvatar(call, profile)
		if call.Err() != nil {
			return nil, call.Err()
		}
		if err != nil && !errors.Is(err, ErrAvatarUnavailable) {
			return nil, err
		}
		entry.key = key
		h.profiles.storeAvatar(profile, entry)
		return entry, nil
	})
	select {
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return nil, "", r.Err
		}
		return r.Val.(avatarEntry).result()
	}
}

type avatarPhoto struct {
	FileID string `json:"file_id"`
	Width  int    `json:"width"`
}

func (h *Hub) fetchAvatar(ctx context.Context, profile BotProfile) (avatarEntry, error) {
	// 仅读取公开头像，和连接测试一样无需配置接收消息的聊天 ID。
	worker, err := NewTelegram(profile.Token, "1", h.dataDir, nil, nil)
	if err != nil || worker == nil {
		return avatarEntry{}, ErrConfig
	}
	if h.AvatarClient != nil {
		base, client := h.AvatarClient()
		if client == nil {
			return avatarEntry{}, ErrConfig
		}
		c := *client
		c.CheckRedirect = worker.HTTP.CheckRedirect
		worker.BaseURL, worker.HTTP = base, &c
	}
	identity := profile.Identity
	if identity.ID == "" {
		if err := worker.call(ctx, "getMe", struct{}{}, &identity); err != nil {
			return avatarEntry{}, errAvatarUpstream
		}
	}
	id, err := identity.ID.Int64()
	if err != nil || id <= 0 {
		return avatarEntry{}, errAvatarUpstream
	}
	var group struct {
		Total  int             `json:"total_count"`
		Photos [][]avatarPhoto `json:"photos"`
	}
	if err := worker.call(ctx, "getUserProfilePhotos", map[string]int64{"user_id": id, "limit": 1}, &group); err != nil {
		return avatarEntry{}, errAvatarUpstream
	}
	if group.Total == 0 || len(group.Photos) == 0 || len(group.Photos[0]) == 0 {
		return avatarEntry{}, ErrAvatarUnavailable
	}
	photos := group.Photos[0]
	chosen := photos[len(photos)-1]
	for _, photo := range photos {
		if photo.Width >= 160 && (chosen.Width < 160 || photo.Width < chosen.Width) {
			chosen = photo
		}
	}
	if strings.TrimSpace(chosen.FileID) == "" {
		return avatarEntry{}, errAvatarUpstream
	}
	var file struct {
		Path string `json:"file_path"`
	}
	if err := worker.call(ctx, "getFile", map[string]string{"file_id": chosen.FileID}, &file); err != nil {
		return avatarEntry{}, errAvatarUpstream
	}
	return worker.downloadAvatar(ctx, file.Path)
}

func (b *Telegram) downloadAvatar(ctx context.Context, filePath string) (avatarEntry, error) {
	if !validTelegramFilePath(filePath) || strings.Contains(filePath, "..") || strings.TrimSpace(filePath) == "" {
		return avatarEntry{}, ErrAvatarUnavailable
	}
	endpoint, err := url.JoinPath(b.BaseURL, "file", "bot"+b.Token, filePath)
	if err != nil {
		return avatarEntry{}, errAvatarUpstream
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return avatarEntry{}, errAvatarUpstream
	}
	// 网络错误可能携带完整请求地址，不能透传错误或上游响应文本。
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return avatarEntry{}, errAvatarUpstream
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return avatarEntry{}, ErrAvatarUnavailable
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > avatarMaxBytes {
		return avatarEntry{}, errAvatarUpstream
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, avatarMaxBytes+1))
	if err != nil || len(data) > avatarMaxBytes || bytes.Contains(data, []byte(b.Token)) {
		return avatarEntry{}, errAvatarUpstream
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		return avatarEntry{data: data, contentType: mime}, nil
	default:
		return avatarEntry{}, ErrAvatarUnavailable
	}
}
