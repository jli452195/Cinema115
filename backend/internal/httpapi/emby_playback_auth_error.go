package httpapi

import (
	"context"
	"errors"
	"net/http"

	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/service"
)

// 只有请求上下文可以证明客户端取消，上游自行取消不能误报为绑定失效。
func playbackAuthorizationFailure(ctx context.Context, err error) (string, int) {
	service.ObservePoolAdmission(ctx, err)
	var admission *service.PoolAdmissionError
	var recovery *service.PoolRecoveryError
	var check *service.PlaybackDriveCheckError
	var upstream *p115.HTTPError
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return "播放请求已取消，未判定账号绑定失效", 499
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return "播放权限查询超时，请稍后重试", http.StatusGatewayTimeout
	case errors.As(err, &recovery):
		return recovery.Error(), http.StatusServiceUnavailable
	case errors.Is(err, service.ErrSecondaryBindingRequired):
		return service.ErrSecondaryBindingRequired.Error(), http.StatusForbidden
	case errors.Is(err, service.ErrPoolCooling):
		return "共享小号正在冷却，请稍后重试", http.StatusServiceUnavailable
	case errors.Is(err, service.ErrUserPlaybackStopped):
		return "USER_PLAYBACK_STOPPED：此播放会话已结束，请重新发起播放", http.StatusConflict
	case errors.Is(err, service.ErrPlaybackDeviceConflict):
		return "USER_DEVICE_CONFLICT：" + service.ErrPlaybackDeviceConflict.Error(), http.StatusConflict
	case errors.Is(err, service.ErrPlaybackDeviceIdentity):
		return "PLAYBACK_DEVICE_REQUIRED：" + service.ErrPlaybackDeviceIdentity.Error(), http.StatusForbidden
	case errors.Is(err, service.ErrUserPlaybackBusy):
		return "播放会话管理暂忙，请稍后重试", http.StatusServiceUnavailable
	case errors.Is(err, service.ErrPoolInvalid):
		return "共享小号登录或目录失效，请联系管理员处理", http.StatusServiceUnavailable
	case errors.Is(err, service.ErrPoolEmpty):
		return "共享池没有可用小号，请联系管理员完成配置", http.StatusServiceUnavailable
	case errors.As(err, &admission):
		return admission.Error(), http.StatusServiceUnavailable
	case errors.Is(err, service.ErrPoolBusy):
		return "共享池会话已满或正在检查，请稍后重试", http.StatusServiceUnavailable
	case errors.Is(err, service.ErrPoolUnavailable), errors.Is(err, p115.ErrRateQueueFull), errors.Is(err, p115.ErrShareThrottled):
		return "共享池暂无可用容量或正在冷却，请稍后重试", http.StatusServiceUnavailable
	case errors.Is(err, p115.ErrShareLoginRequired):
		return "115 网盘登录已失效，请重新登录", http.StatusForbidden
	case errors.Is(err, p115.ErrPlaybackDirectory):
		return "115 网盘播放目录不可用，请检查目录配置", http.StatusForbidden
	case errors.As(err, &check):
		if errors.As(err, &upstream) && upstream.Status == http.StatusTooManyRequests {
			return "115 网盘核验请求过于频繁，请稍后重试", http.StatusServiceUnavailable
		}
		return check.Error(), http.StatusBadGateway
	case errors.Is(err, service.ErrPlaybackIdentityUnavailable), errors.Is(err, context.Canceled):
		return "Emby 播放身份查询暂不可用，请稍后重试", http.StatusBadGateway
	default:
		return "播放权限或账号绑定不可用，已停止取链", http.StatusForbidden
	}
}
