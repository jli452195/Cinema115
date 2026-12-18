package p115

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCloudClientDeleteTasksKeepFilesBatch(t *testing.T) {
	var forms []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Form.Get("ac") != "task_del" {
			t.Fatalf("unexpected ac=%s", r.Form.Get("ac"))
		}
		if r.Form.Has("flag") {
			t.Fatalf("must never send flag on task_del: %v", r.Form)
		}
		forms = append(forms, r.Form)
		_, _ = w.Write([]byte(`{"state":true,"data":{}}`))
	}))
	defer srv.Close()

	c := NewCloudClient()
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()

	// 45 个去重哈希 + 2 个重复哈希，应拆为 40 + 5 两批，且不传 flag。
	hashes := make([]string, 0, 47)
	for i := 0; i < 45; i++ {
		hashes = append(hashes, strings.Repeat("a", 30)+hex2(i))
	}
	hashes = append(hashes, hashes[0], strings.ToUpper(hashes[1]))

	if err := c.DeleteTasksKeepFiles(context.Background(), "UID=2_A", hashes); err != nil {
		t.Fatalf("batch delete failed: %v", err)
	}
	if len(forms) != 2 {
		t.Fatalf("want 2 chunks, got %d", len(forms))
	}
	if forms[0].Get("hash[39]") == "" || forms[0].Get("hash[40]") != "" {
		t.Fatalf("first chunk size unexpected: %v", len(forms[0]))
	}
	if forms[1].Get("hash[4]") == "" || forms[1].Get("hash[5]") != "" {
		t.Fatalf("second chunk size unexpected: %v", len(forms[1]))
	}
	if err := c.DeleteTasksKeepFiles(context.Background(), "UID=2_A", []string{"bad-hash"}); err == nil {
		t.Fatal("invalid hash should fail")
	}
}

func TestCloudClientListED2KTasksCompleteAndIncomplete(t *testing.T) {
	hash1 := "0123456789abcdef0123456789abcdef"
	hash2 := "fedcba9876543210fedcba9876543210"
	var total int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload := map[string]any{
			"state": true,
			"count": total,
			"tasks": []map[string]any{
				{
					"info_hash":   hash1,
					"name":        "ep01.mkv",
					"size":        100,
					"wp_path_id":  "101",
					"file_id":     "88",
					"status":      2,
					"percentDone": 100,
				},
				{
					"info_hash":      hash2,
					"name":           "ep02.mkv",
					"size":           200,
					"wp_path_id":     "101",
					"display_status": "downloading",
				},
			},
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer srv.Close()

	c := NewCloudClient()
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()

	total = 2
	obs, complete, err := c.ListED2KTasks(context.Background(), "UID=2_A", 100)
	if err != nil || !complete || len(obs) != 2 {
		t.Fatalf("want complete=true len=2, got complete=%v len=%d err=%v", complete, len(obs), err)
	}
	if obs[hash1].State != "completed" || obs[hash1].ResultID != "88" || obs[hash1].TargetCID != "101" {
		t.Fatalf("unexpected obs1: %+v", obs[hash1])
	}
	if obs[hash2].State != "downloading" {
		t.Fatalf("unexpected obs2: %+v", obs[hash2])
	}

	total = 150
	_, complete, err = c.ListED2KTasks(context.Background(), "UID=2_A", 100)
	if err != nil || complete {
		t.Fatalf("want complete=false when total>len, got complete=%v err=%v", complete, err)
	}
}

func hex2(n int) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[(n>>4)&0xf], digits[n&0xf]})
}

func TestCloudListED2KRequiresExplicitTotalAndConsistentProgress(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, total string
		complete    bool
	}{
		{"未知总数", "", false},
		{"明确总数", `"total":1,`, true},
		{"总数冲突", `"count":1,"total":2,`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"state":true,` + tc.total + `"tasks":[{"info_hash":"` + hash + `","status":2,"percentDone":100,"display_percent":90}]}`))
			}))
			defer srv.Close()
			c := NewCloudClient()
			c.BaseURL, c.HTTP = srv.URL, srv.Client()
			obs, complete, err := c.ListED2KTasks(context.Background(), "UID=2_A", 100)
			if err != nil || complete != tc.complete || !obs[hash].Present || obs[hash].State != "unknown" {
				t.Fatalf("完整页=%v，任务=%+v，错误=%v", complete, obs[hash], err)
			}
		})
	}
}
