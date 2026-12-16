package p115

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestRelayUploadTicketReuseAndFailure(t *testing.T) {
	c := NewShareClient()
	tickets, posts := 0, 0
	fail := false
	c.HTTP.Transport = metadataTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/files/uploadinfo":
			tickets++
			return instantResponse(200, []byte(`{"user_id":123,"userkey":"fixture"}`)), nil
		case "/4.0/initupload.php":
			posts++
			if fail {
				return nil, context.DeadlineExceeded
			}
			return instantResponse(200, encryptedInstantResponse(t, `{"status":2,"file_id":"79"}`)), nil
		default:
			t.Fatal("预检入口重复读取目录")
		}
		return nil, nil
	})
	info := testInstantInfo()
	run := func(scope, credential string) error {
		_, err := c.UploadRelay(context.Background(), info, scope, "8", credential)
		return err
	}
	if !errors.Is(run("main", "UID=123_A"), ErrInstantNotSubmitted) || tickets != 0 {
		t.Fatal("缺少授权仍请求上游")
	}
	info.CheckInstantAuthorization = func() error { return nil }
	for _, pair := range [][2]string{{"main", "UID=123_A"}, {"main", "UID=123_A"}, {"main", "UID=123_B"}, {"other", "UID=123_B"}} {
		if err := run(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	if tickets != 3 || posts != 4 {
		t.Fatalf("票据未复用或跨账号复用 %d/%d", tickets, posts)
	}
	fail = true
	if err := run("main", "UID=123_A"); !errors.Is(err, ErrInstantUncertain) || errors.Is(err, ErrInstantNotSubmitted) {
		t.Fatal("未保留未知提交语义")
	}
	fail = false
	if err := run("main", "UID=123_A"); err != nil || tickets != 4 || posts != 6 {
		t.Fatal("失败后票据未失效", err)
	}
}

func TestRelayInstantSourceConflict(t *testing.T) {
	ctx := context.Background()
	c := NewShareClient()
	posts := 0
	c.HTTP.Transport = metadataTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/files/uploadinfo":
			return instantResponse(200, []byte(`{"user_id":123,"userkey":"fixture"}`)), nil
		case "/4.0/initupload.php":
			posts++
			return instantResponse(200, encryptedInstantResponse(t, `{"status":7,"sign_key":"key","sign_check":"1-3"}`)), nil
		default:
			t.Fatal("冲突后不能读取片段或再次提交")
		}
		return nil, nil
	})
	info := testInstantInfo()
	info.CheckInstantAuthorization = func() error { return nil }
	info.ResolveRangeSHA1 = func(context.Context, int64, int64) (string, error) {
		_, _, err := parsePickCodeInfo([]byte(`{"88":{"file_id":89,"pick_code":"pick123"}}`), "pick123")
		return "", err
	}
	result, err := c.UploadRelay(ctx, info, "main", "8", "UID=123_A")
	if result != nil || posts != 1 || !errors.Is(err, ErrInstantSourceConflict) || !errors.Is(err, ErrInstantNotSubmitted) || errors.Is(err, ErrPlaybackRangeUnavailable) {
		t.Fatal("二次校验未保留身份冲突与未写入标记", err)
	}
	info.SHA1 = "invalid"
	if _, err := c.completePickCodeInstantInfo(ctx, info, "88", "pick123", "UID=123_A"); !errors.Is(err, ErrInstantSourceConflict) {
		t.Fatal("非空畸形哈希未识别为冲突", err)
	}
}

func TestRelayInstantMissingHashMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		status       int
		conflict     bool
	}{
		{"不同文件编号", `"fid":"89"`, 200, true},
		{"文件编号冲突", `"fid":"88","file_id":"89"`, 200, true},
		{"目录冲突", `"fid":"88","category_id":"1","cid":"2"`, 200, true},
		{"大小冲突", `"fid":"88","s":100,"file_size":99`, 200, true},
		{"哈希冲突", `"fid":"88","sha":"AAAA","sha1":"BBBB"`, 200, true},
		{"提取码冲突", `"fid":"88","pc":"abc12345","pick_code":"xyz12345"`, 200, true},
		{"文件名冲突", `"fid":"88","n":"a","file_name":"b"`, 200, true},
		{"与取链大小冲突", `"fid":"88","s":101,"pc":"abc12345","sha":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"`, 200, true},
		{"与取链提取码冲突", `"fid":"88","s":100,"pc":"xyz12345","sha":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"`, 200, true},
		{"缺哈希且大小冲突", `"fid":"88","pc":"abc12345","file_size":101`, 200, true},
		{"仅大小且冲突", `"s":"101"`, 200, true},
		{"仅提取码且冲突", `"pick_code":"xyz12345"`, 200, true},
		{"哈希缺失但身份一致", `"fid":"88","pc":"abc12345","s":"100"`, 200, false},
		{"部分字段无效", `"fid":"88","pc":"x","s":0`, 200, false},
		{"缺失编号", `"pc":"abc12345"`, 200, false},
		{"网络超时", "", 0, false},
		{"限流", "", 429, false},
		{"上游异常", "", 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewShareClient()
			c.ReadRetryDelays = nil
			posts, reads := 0, 0
			c.HTTP.Transport = metadataTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/files/uploadinfo":
					return instantResponse(200, []byte(`{"user_id":123,"userkey":"fixture"}`)), nil
				case "/4.0/initupload.php":
					posts++
					return instantResponse(200, encryptedInstantResponse(t, `{"status":7,"sign_key":"key","sign_check":"1-3"}`)), nil
				case "/files/get_info":
					reads++
					if r.URL.Query().Get("file_id") != "88" || CookieUserID(r.Header.Get("Cookie")) != "22" {
						t.Fatal("精查来源错误")
					}
					if tc.status == 0 {
						return nil, context.DeadlineExceeded
					}
					return instantResponse(tc.status, []byte(`{"state":true,"data":[{`+tc.fields+`}]}`)), nil
				default:
					t.Fatal("精查失败后仍请求片段")
				}
				return nil, nil
			})
			info := testInstantInfo()
			info.CheckInstantAuthorization = func() error { return nil }
			info.ResolveRangeSHA1 = func(ctx context.Context, _, _ int64) (string, error) {
				// 从解密后的取链响应开始，使用正式解析器和缺哈希精查逻辑。
				source, id, err := parsePickCodeInfo([]byte(`{"88":{"pick_code":"abc12345","file_size":100,"file_name":"video.mkv","url":{"url":"https://cdn.115.com/video"}}}`), "abc12345")
				if err != nil || source.SHA1 != "" {
					t.Fatal("取链回执无效", err)
				}
				_, err = c.completePickCodeInstantInfo(ctx, source, id, "abc12345", "UID=22_A")
				return "", err
			}
			got, err := c.UploadRelay(context.Background(), info, "main", "8", "UID=123_A")
			if got != nil || posts != 1 || reads != 1 || !errors.Is(err, ErrInstantNotSubmitted) || errors.Is(err, ErrInstantSourceConflict) != tc.conflict {
				t.Fatal("未正确区分冲突与暂时不可读", posts, reads, err)
			}
		})
	}
}

func TestRelayDirectoryCollisionRejected(t *testing.T) {
	c := NewShareClient()
	c.HTTP.Transport = metadataTransport(func(r *http.Request) (*http.Response, error) {
		return instantResponse(200, []byte(`{"state":false,"cid":"99","error":"同名目录"}`)), nil
	})
	if id, err := c.CreateDirectory(context.Background(), "0", "test", "UID=123_A"); id != "" || !errors.Is(err, ErrDriveRejected) {
		t.Fatal("误收同名目录")
	}
}
