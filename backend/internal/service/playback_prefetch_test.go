package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"strm115/backend/internal/client/p115"
)

type prefetchRoundTrip func(*http.Request) (*http.Response, error)

func (f prefetchRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type lazyPlaybackSource struct {
	*quickSearchFake
	source *p115.ShareClient
}

func (f *lazyPlaybackSource) PlaybackPickCodeSource(ctx context.Context, account, pc, cookie string) (*p115.DownloadInfo, error) {
	return f.source.PlaybackPickCodeSource(ctx, account, pc, cookie)
}

func TestRedirect115SkipsPrimaryURLWithoutChallenge(t *testing.T) {
	for _, mode := range []string{"hit", "miss", "error", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s, base, selected := setupFastCache(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			source := p115.NewShareClient()
			reads := 0
			source.HTTP.Transport = prefetchRoundTrip(func(r *http.Request) (*http.Response, error) {
				reads++
				if r.URL.Path != "/files/supervision" || r.Header.Get("Cookie") != "UID=11_A" {
					t.Error("未要求二次校验时只允许读取主账号元数据", r.URL.Path)
					return nil, context.Canceled
				}
				body := fmt.Sprintf(`{"state":true,"data":{"file_id":"12","file_name":"v.mkv","file_size":"100","file_sha1":"%s"}}`, strings.Repeat("A", 40))
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			f := &quickSearchFake{fastCacheFake: base}
			f.quick = func(ctx context.Context, hash, cookie string) (*p115.DrivePlaybackFile, error) {
				switch mode {
				case "hit":
					file := p115.DrivePlaybackFile{ID: "123", PickCode: "pick123", Size: 100, SHA1: hash}
					base.files = append(base.files, file)
					return &file, nil
				case "error":
					return nil, p115.ErrDriveRejected
				case "cancel":
					cancel()
					return nil, ctx.Err()
				}
				return nil, nil
			}
			s.client = &lazyPlaybackSource{f, source}
			_, _, err := s.ResolvePickCodeWithReport(WithRedirect115SHA1(ctx, ""), selected, "pickaaa", "UID=11_A", "player", "source")
			wantUploads := 0
			if mode == "miss" {
				wantUploads = 1
			}
			if (err != nil) != (mode == "error" || mode == "cancel") || reads != 1 || len(f.queries) != 1 || f.ordinary != 0 || base.uploads != wantUploads {
				t.Fatal("请求次数或秒传结果不符", err, reads, len(f.queries), f.ordinary, base.uploads)
			}
		})
	}
}
