package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const avatarTestToken = "123:private-test-avatar"
const avatarTestJPEG = "\xff\xd8\xffimage"
const avatarTestPhotos = `{"ok":true,"result":{"total_count":1,"photos":[[{"file_id":"large","width":640},{"file_id":"best","width":160},{"file_id":"small","width":80}]]}}`

func avatarTestHub(t *testing.T, handler http.HandlerFunc, identity Identity) (*Hub, string) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	h, err := NewHub(t.TempDir(), "test-secret", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.AvatarClient = func() (string, *http.Client) { return server.URL, server.Client() }
	id, err := h.Add("头像测试")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := h.Profiles().Get(id)
	p.Token, p.Identity = avatarTestToken, identity
	if err := h.Profiles().Update(p, p.Revision); err != nil {
		t.Fatal(err)
	}
	return h, id
}

func ageAvatar(p *BotProfiles, id string, age time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry := p.avatars[id]
	entry.storedAt = time.Now().Add(-age)
	p.avatars[id] = entry
}

func TestBotAvatarPhotosAndCache(t *testing.T) {
	for _, tc := range []struct {
		mime, data string
	}{
		{"image/jpeg", avatarTestJPEG},
		{"image/jpeg", avatarTestJPEG + strings.Repeat("x", (256<<10)-len(avatarTestJPEG))},
		{"image/png", "\x89PNG\r\n\x1a\nimage"},
		{"image/webp", "RIFF\x04\x00\x00\x00WEBPVP8 "},
	} {
		t.Run(tc.mime, func(t *testing.T) {
			var hits atomic.Int32
			h, id := avatarTestHub(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if !strings.HasPrefix(r.URL.Path, "/file/") && r.Method != http.MethodPost {
					t.Error("Bot API 应使用 POST")
				}
				switch r.URL.Path {
				case "/bot" + avatarTestToken + "/getMe":
					fmt.Fprint(w, `{"ok":true,"result":{"id":9876543210,"is_bot":true}}`)
				case "/bot" + avatarTestToken + "/getUserProfilePhotos":
					var params map[string]int64
					if json.NewDecoder(r.Body).Decode(&params) != nil || params["user_id"] != 9876543210 || params["limit"] != 1 {
						t.Error("没有按本次身份只查询最新头像")
					}
					fmt.Fprint(w, avatarTestPhotos)
				case "/bot" + avatarTestToken + "/getFile":
					var params map[string]string
					if json.NewDecoder(r.Body).Decode(&params) != nil || params["file_id"] != "best" {
						t.Error("应选择满足 160 像素的最小图片")
					}
					fmt.Fprint(w, `{"ok":true,"result":{"file_path":"photos/a b.jpg"}}`)
				case "/file/bot" + avatarTestToken + "/photos/a b.jpg":
					if r.Method != http.MethodGet || !strings.HasSuffix(r.RequestURI, "/photos/a%20b.jpg") {
						t.Error("下载地址未转义")
					}
					w.Header().Set("Content-Type", "text/html")
					fmt.Fprint(w, tc.data)
				default:
					t.Error("意外的上游请求")
					w.WriteHeader(500)
				}
			}, Identity{})
			for i, expected := range []int32{4, 4, 8} {
				if i > 0 {
					ageAvatar(h.profiles, id, time.Duration(13+i)*time.Minute)
				}
				data, mime, err := h.BotAvatar(context.Background(), id)
				if err != nil || mime != tc.mime || string(data) != tc.data || hits.Load() != expected {
					t.Fatal(mime, hits.Load(), err)
				}
				data[0] = 0
			}
		})
	}
}

func TestBotAvatarSingleflightAndNegativeCache(t *testing.T) {
	var hits atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	h, id := avatarTestHub(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getUserProfilePhotos") {
			t.Error("已知身份不应调用其他接口")
		}
		if hits.Add(1) == 1 {
			close(started)
			<-release
		}
		fmt.Fprint(w, `{"ok":true,"result":{"total_count":0,"photos":[]}}`)
	}, Identity{ID: "321"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, _, err := h.BotAvatar(ctx, id)
		first <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("未开始查询头像")
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := h.BotAvatar(context.Background(), id); !errors.Is(err, ErrAvatarUnavailable) {
				t.Error("共享查询结果不正确", err)
			}
		}()
	}
	cancel()
	err := <-first
	close(release)
	wg.Wait()
	if !errors.Is(err, context.Canceled) || hits.Load() != 1 {
		t.Fatal("单个调用取消不应打断其他调用或重复请求", err, hits.Load())
	}
	for i, expected := range []int32{1, 2} {
		ageAvatar(h.profiles, id, time.Duration(4+i)*time.Minute)
		if _, _, err := h.BotAvatar(context.Background(), id); !errors.Is(err, ErrAvatarUnavailable) || hits.Load() != expected {
			t.Fatal("无头像结果应缓存五分钟", err, hits.Load())
		}
	}
}

func TestBotAvatarInvalidationAndTokenIsolation(t *testing.T) {
	var downloads atomic.Int32
	h, id := avatarTestHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUserProfilePhotos"):
			fmt.Fprint(w, `{"ok":true,"result":{"total_count":1,"photos":[[{"file_id":"first","width":90},{"file_id":"last","width":100}]]}}`)
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			var params map[string]string
			if json.NewDecoder(r.Body).Decode(&params) != nil || params["file_id"] != "last" {
				t.Error("全部小于 160 像素时应选择最后一张")
			}
			fmt.Fprint(w, `{"ok":true,"result":{"file_path":"photos/avatar.jpg"}}`)
		case strings.HasPrefix(r.URL.Path, "/file/"):
			downloads.Add(1)
			fmt.Fprint(w, avatarTestJPEG, strings.Contains(r.URL.Path, avatarTestToken))
		default:
			w.WriteHeader(500)
		}
	}, Identity{ID: "321"})
	ctx := context.Background()
	check := func(old bool, n int32) {
		t.Helper()
		data, _, err := h.BotAvatar(ctx, id)
		if err != nil || string(data) != fmt.Sprint(avatarTestJPEG, old) || downloads.Load() != n {
			t.Fatal("返回了过期头像或未使用固定凭据", err, downloads.Load())
		}
	}
	empty := func() {
		t.Helper()
		if len(h.profiles.avatars) != 0 {
			t.Fatal("配置变更后头像缓存未清除")
		}
	}
	check(true, 1)
	old, _ := h.Profiles().Get(id)
	oldEntry := h.profiles.avatars[id]
	if strings.Contains(oldEntry.key, avatarTestToken) {
		t.Fatal("缓存键含凭据明文")
	}
	changed := old
	changed.Token, changed.Identity.ID = "456:new-token", "456"
	if err := h.Profiles().Update(changed, old.Revision); err != nil {
		t.Fatal(err)
	}
	empty()
	check(false, 2)
	h.profiles.storeAvatar(old, oldEntry)
	check(false, 2)
	p, _ := h.Profiles().Get(id)
	p.Name = "新名称"
	if err := h.Update(ctx, p, p.Revision); err != nil {
		t.Fatal(err)
	}
	empty()
	check(false, 3)
	p, _ = h.Profiles().Get(id)
	if err := h.ClearToken(id, p.Revision); err != nil {
		t.Fatal(err)
	}
	empty()
	if _, _, err := h.BotAvatar(ctx, id); !errors.Is(err, ErrAvatarUnavailable) {
		t.Fatal(err)
	}
	p, _ = h.Profiles().Get(id)
	if err := h.Profiles().Update(old, p.Revision); err != nil {
		t.Fatal(err)
	}
	check(true, 4)
	p, _ = h.Profiles().Get(id)
	if err := h.Delete(id, p.Revision); err != nil {
		t.Fatal(err)
	}
	empty()
	if _, _, err := h.BotAvatar(ctx, id); !errors.Is(err, ErrBotMissing) {
		t.Fatal(err)
	}
}

func TestBotAvatarCacheBound(t *testing.T) {
	p := &BotProfiles{}
	for i := 0; i <= 64; i++ {
		profile := BotProfile{ID: fmt.Sprint(i), Revision: 1}
		p.value.Profiles = append(p.value.Profiles, profile)
		p.storeAvatar(profile, avatarEntry{key: profile.ID})
		if i == 0 {
			ageAvatar(p, profile.ID, time.Hour)
		}
	}
	if _, ok := p.avatars["0"]; ok || len(p.avatars) != 64 {
		t.Fatal("未按最早写入时间淘汰缓存")
	}
}

func TestBotAvatarRejectsUnsafeResponses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		missing bool
	}{
		{"oversize", 200, avatarTestJPEG + strings.Repeat("x", 256<<10), false},
		{"not_image", 200, "<svg/>", true},
		{"echo", 200, avatarTestJPEG + avatarTestToken, false},
		{"missing", 404, avatarTestToken, true},
		{"upstream", 503, avatarTestToken, false},
		{"redirect", 302, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var downloads atomic.Int32
			h, id := avatarTestHub(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/getUserProfilePhotos"):
					fmt.Fprint(w, avatarTestPhotos)
				case strings.HasSuffix(r.URL.Path, "/getFile"):
					fmt.Fprint(w, `{"ok":true,"result":{"file_path":"avatar"}}`)
				case strings.HasSuffix(r.URL.Path, "/avatar"):
					downloads.Add(1)
					w.Header().Set("Location", "/forbidden")
					w.Header().Set("Content-Type", "image/jpeg")
					w.WriteHeader(tc.status)
					w.(http.Flusher).Flush()
					fmt.Fprint(w, tc.body)
				default:
					t.Error("不允许跟随重定向")
				}
			}, Identity{ID: "123"})
			for i := 0; i < 2; i++ {
				data, mime, err := h.BotAvatar(context.Background(), id)
				if err == nil || errors.Is(err, ErrAvatarUnavailable) != tc.missing || strings.Contains(err.Error(), avatarTestToken) || len(data) != 0 || mime != "" {
					t.Fatal("上游异常未安全拒绝")
				}
			}
			if tc.missing && downloads.Load() != 1 || !tc.missing && downloads.Load() != 2 {
				t.Fatal("下载失败的缓存策略错误", downloads.Load())
			}
		})
	}
}

func TestBotAvatarPathAndNetworkErrors(t *testing.T) {
	worker, _ := NewTelegram(avatarTestToken, "1", "", nil, nil)
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("非法路径触达下载接口") }))
	worker.BaseURL = server.URL
	worker.HTTP = server.Client()
	for _, path := range []string{"", " ", "../a", "a..b", "/a", "a\\b", "a?b", "a#b", "a\nb", "https://example.org", "a/%2e%2e/b"} {
		if _, err := worker.downloadAvatar(context.Background(), path); !errors.Is(err, ErrAvatarUnavailable) {
			t.Fatal("非法路径未被拒绝", path)
		}
	}
	server.Close()
	if _, err := worker.downloadAvatar(context.Background(), "photos/a"); err == nil || strings.Contains(err.Error(), avatarTestToken) || strings.Contains(err.Error(), server.URL) {
		t.Fatal("网络错误必须脱敏")
	}
}

func TestBotAvatarAPIRedirectAndInvalidIdentity(t *testing.T) {
	var calls atomic.Int32
	h, id := avatarTestHub(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getMe") {
			t.Error("不能跟随 API 重定向，或用无效身份查询头像")
			w.WriteHeader(500)
			return
		}
		if calls.Add(1) == 1 {
			http.Redirect(w, r, "/forbidden", http.StatusTemporaryRedirect)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"id":0}}`)
	}, Identity{})
	for i := 0; i < 2; i++ {
		if _, _, err := h.BotAvatar(context.Background(), id); !errors.Is(err, errAvatarUpstream) {
			t.Fatal("无效的上游响应应返回脱敏错误")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("上游协议错误不应写入无头像缓存")
	}
}
