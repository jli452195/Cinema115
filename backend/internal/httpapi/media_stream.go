package httpapi

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"runtime"
	"sync/atomic"
	"syscall"

	"github.com/gin-gonic/gin"
	"strm115/backend/internal/client/p115"
)

var errMediaRedirect = errors.New("下载跳转地址无效")

type mediaStreamStatusError int

func (e mediaStreamStatusError) Error() string { return fmt.Sprintf("媒体返回 HTTP %d", e) }

type mediaTLSHandshakeError struct{ cause error }

func (*mediaTLSHandshakeError) Error() string   { return "媒体 TLS 握手失败" }
func (e *mediaTLSHandshakeError) Unwrap() error { return e.cause }

func mediaConnectionReset(err error) bool {
	const windowsConnectionReset = syscall.Errno(10054)
	return errors.Is(err, syscall.ECONNRESET) || runtime.GOOS == "windows" && errors.Is(err, windowsConnectionReset)
}

// 只记录失败类别，避免将携带签名的下载地址写入日志。
func mediaStreamFailureReason(err error) string {
	var status mediaStreamStatusError
	var handshake *mediaTLSHandshakeError
	var dns *net.DNSError
	var network net.Error
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.Is(err, errMediaRedirect):
		return "媒体跳转地址未通过校验"
	case errors.As(err, &dns):
		return "媒体域名解析失败"
	case errors.As(err, &handshake):
		switch {
		case mediaConnectionReset(err):
			return "媒体 TLS 握手时连接被重置"
		case errors.As(err, &network) && network.Timeout():
			return "媒体 TLS 握手超时"
		default:
			return handshake.Error()
		}
	case mediaConnectionReset(err):
		return "媒体连接被重置"
	case errors.As(err, &network) && network.Timeout():
		return "读取媒体超时"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "媒体连接提前断开"
	default:
		return "媒体连接或传输出错"
	}
}

func requestMedia(client *http.Client, req *http.Request) (*http.Response, error) {
	var failedHandshake atomic.Pointer[mediaTLSHandshakeError]
	trace := &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err != nil {
				failedHandshake.Store(&mediaTLSHandshakeError{cause: err})
			}
		},
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if handshake := failedHandshake.Load(); handshake != nil && errors.Is(err, handshake.cause) {
		return nil, handshake
	}
	return resp, err
}

// 分享、目录和 ED2K STRM 共用原文件传输，媒体请求不携带账号凭据。
func streamMedia(c *gin.Context, client *http.Client, link, name string, onReady func()) error {
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, link, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", p115.PlaybackUserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	for _, h := range []string{"Range", "If-Range"} {
		if v := c.GetHeader(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := requestMedia(client, req)
	var handshake *mediaTLSHandshakeError
	// 握手失败时还未发送读取请求，可以用原地址和 Range 再试一次。
	if (req.Method == http.MethodGet || req.Method == http.MethodHead) && req.Context().Err() == nil &&
		errors.As(err, &handshake) && mediaConnectionReset(err) {
		resp, err = requestMedia(client, req)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		return mediaStreamStatusError(resp.StatusCode)
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			c.Header(h, v)
		}
	}
	c.Header("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name}))
	c.Status(resp.StatusCode)
	// 响应头发出后，正文传输失败时不可追加 JSON 错误。
	c.Writer.WriteHeaderNow()
	if onReady != nil {
		onReady()
	}
	if c.Request.Method == http.MethodHead {
		return nil
	}
	_, err = io.Copy(c.Writer, resp.Body)
	return err
}
