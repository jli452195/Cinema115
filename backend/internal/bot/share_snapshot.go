package bot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"strm115/backend/internal/service"
)

// 使用独立的派生密钥，配置文件及进度文件均不保存该密钥。
func deriveShareKey(secret string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("cinema115/telegram/share-state/v1"))
	return mac.Sum(nil)
}

// 在旧版摘要上再做带密钥的认证，迁移旧队列时无需猜测原提取码。
func (b *Telegram) shareMAC(purpose, digest string) string {
	key := b.shareKey
	if len(key) == 0 {
		// 独立构造的测试实例没有 Hub 注入的服务端密钥。
		key = deriveShareKey(b.Token)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(purpose + "\x00" + b.BotID + "\x00" + digest))
	return "h1:" + hex.EncodeToString(mac.Sum(nil))
}

// 原指纹只作为认证输入，不能直接写入进度文件。
func shareFingerprint(settings service.AutomationSettings) (*service.AutomationSettings, string) {
	data, _ := json.Marshal(settings)
	settings.FixedSharePassword = ""
	return &settings, service.DirectLinkKey(string(data))
}

func (b *Telegram) shareSnapshot(settings service.AutomationSettings) (*service.AutomationSettings, string) {
	safe, hash := shareFingerprint(settings)
	return safe, b.shareMAC("settings", hash)
}

// 模式和附件也间接引用分享配置。保留原代次，且按钮数据仍须在 64 字节内。
func (b *Telegram) protectShareModeKey(key string) string {
	const prefix = "share_strm."
	raw, suffix, _ := strings.Cut(key, ":")
	if !strings.HasPrefix(raw, prefix) || len(raw) != len(prefix)+32 {
		return key
	}
	signed := prefix + "h1-" + strings.TrimPrefix(b.shareMAC("mode", raw), "h1:")[:32]
	if suffix != "" {
		signed += ":" + suffix
	}
	return signed
}

var sharePasswordParam = regexp.MustCompile(`[?&]password=[a-zA-Z0-9]{4}\b`)

// 新分享的链接本身也带提取码。只改落盘副本，发送中的回复仍使用原始结果。
func (b *Telegram) shareResultDigest(s *telegramState) string {
	var fields []string
	if s.Pending != nil {
		fields = append(fields, s.Pending.Text, s.Pending.PreviewURL)
	}
	if s.Batch.TextResult != nil {
		fields = append(fields, s.Batch.TextResult.Shares...)
	}
	return b.shareMAC("reply", service.DirectLinkKey(fields...))
}

func (s *telegramState) mapShareResults(replace func(string) string) {
	if s.Pending != nil {
		reply := *s.Pending
		reply.Text, reply.PreviewURL = replace(reply.Text), replace(reply.PreviewURL)
		s.Pending = &reply
	}
	if s.Batch.TextResult != nil {
		batch := *s.Batch
		result := *batch.TextResult
		result.Shares = slices.Clone(result.Shares)
		for i, link := range result.Shares {
			result.Shares[i] = replace(link)
		}
		batch.TextResult = &result
		s.Batch = &batch
	}
}

func (b *Telegram) maskShareResults(s *telegramState) {
	if s.Batch == nil || s.Batch.ShareSettings == nil {
		return
	}
	settings := *s.Batch.ShareSettings
	_, noPassword := b.shareSnapshot(settings)
	if hmac.Equal([]byte(noPassword), []byte(s.Batch.ShareSettingsDigest)) {
		return
	}
	masked := false
	hash := b.shareResultDigest(s)
	s.mapShareResults(func(text string) string {
		return sharePasswordParam.ReplaceAllStringFunc(text, func(param string) string {
			settings.FixedSharePassword = param[len(param)-4:]
			if _, digest := b.shareSnapshot(settings); !hmac.Equal([]byte(digest), []byte(s.Batch.ShareSettingsDigest)) {
				return param
			}
			masked = true
			return param[:len(param)-4] + "****"
		})
	})
	if masked {
		s.ShareReplyDigest = hash
	}
}

// 配置和完整原文都能核验时才恢复，避免将新提取码填入旧链接或用户提供的占位文本。
func (b *Telegram) restoreShareResults(s *telegramState) bool {
	hash := s.ShareReplyDigest
	s.ShareReplyDigest = ""
	if hash != "" && s.Batch != nil {
		current, hint := b.resolveShareSettings(s.Batch.ShareSettings, s.Batch.ShareSettingsDigest)
		if hint == "" && current.FixedSharePassword != "" {
			restored := *s
			restored.mapShareResults(func(text string) string {
				return strings.ReplaceAll(text, "password=****", "password="+current.FixedSharePassword)
			})
			if hmac.Equal([]byte(b.shareResultDigest(&restored)), []byte(hash)) {
				*s = restored
				return false
			}
		}
	}
	// 配置变化或旧文件缺少校验记录时，不能把占位链接当作真实结果补发。
	changed := hash != ""
	if s.Pending != nil && s.Pending.removeMaskedLink() {
		changed = true
	}
	if s.Batch != nil && s.Batch.TextResult != nil {
		result := s.Batch.TextResult
		n := len(result.Shares)
		result.Shares = slices.DeleteFunc(result.Shares, func(link string) bool { return strings.Contains(link, "password=****") })
		if n != len(result.Shares) {
			result.SharesOmitted = true
			changed = true
		}
	}
	return changed
}

func (p *pendingReply) removeMaskedLink() bool {
	if !strings.Contains(p.Text, "password=****") && !strings.Contains(p.PreviewURL, "password=****") {
		return false
	}
	p.PreviewURL = ""
	p.ParseMode = ""
	p.Text = "无法恢复原分享提取码，请到管理页核对原任务链接与提取码。"
	return true
}

// 旧记录只能用自身保存的配置补摘要，不能从当前账号或设置推断。
func (b *Telegram) sanitizeShareSnapshots(s *telegramState) bool {
	changed := false
	upgrade := func(purpose string, digest *string) {
		if len(*digest) == sha256.Size*2 {
			*digest = b.shareMAC(purpose, *digest)
			changed = true
		}
	}
	upgrade("reply", &s.ShareReplyDigest)
	upgradeKey := func(key *string) {
		if signed := b.protectShareModeKey(*key); signed != *key {
			*key = signed
			changed = true
		}
	}
	for _, doc := range s.TextDocuments {
		if doc != nil {
			upgradeKey(&doc.ModeKey)
			for i := range doc.TargetKeys {
				upgradeKey(&doc.TargetKeys[i])
			}
		}
	}
	clean := func(settings **service.AutomationSettings, digest *string) {
		upgrade("settings", digest)
		if *settings == nil || (*settings).FixedSharePassword == "" && *digest != "" {
			return
		}
		safe, hash := b.shareSnapshot(**settings)
		*settings = safe
		if *digest == "" {
			*digest = hash
		}
		changed = true
	}
	for _, batch := range s.Queue {
		if batch != nil {
			clean(&batch.ShareSettings, &batch.ShareSettingsDigest)
		}
	}
	if batch := s.Batch; batch != nil {
		clean(&batch.ShareSettings, &batch.ShareSettingsDigest)
	}
	for _, selection := range s.ResourceSelections {
		if selection != nil {
			for i := range selection.Choices {
				c := &selection.Choices[i]
				clean(&c.ShareSettings, &c.ShareSettingsDigest)
			}
		}
	}
	for _, lock := range s.ChatModes {
		if lock != nil {
			upgradeKey(&lock.Key)
			clean(&lock.Choice.ShareSettings, &lock.Choice.ShareSettingsDigest)
		}
	}
	return changed
}

func (b *Telegram) resolveShareSettings(saved *service.AutomationSettings, digest string) (service.AutomationSettings, string) {
	if !b.ShareEnabled || b.Settings == nil || saved == nil {
		return service.AutomationSettings{}, "分享 STRM 的 Bot 分配已变化，请重新发送"
	}
	current, err := b.Settings.TelegramShareSettings(b.BotID)
	if err != nil {
		return service.AutomationSettings{}, "请检查分享 STRM 的主账号、输出目录、服务地址和 Bot 配置"
	}
	if digest == "" {
		saved, digest = b.shareSnapshot(*saved)
	}
	safe, hash := b.shareSnapshot(current)
	if !hmac.Equal([]byte(digest), []byte(hash)) || *saved != *safe {
		return service.AutomationSettings{}, "分享 STRM 设置已变化，请重新发送"
	}
	return current, ""
}
