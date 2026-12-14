package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutomationSettingsLegacyOutputWhitespace(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "automation.json")
	data := []byte(`{"generation":{"baseUrl":"http://nas:8115","outputDir":" strm "}}`)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewAutomationStore(file, root, "")
	if err != nil {
		t.Fatal("旧配置中的外层空白不应阻止启动", err)
	}
	if got, err := ResolveOutputDirectory(root, store.Value().Generation.OutputDir); err != nil || got != filepath.Join(root, "strm") {
		t.Fatal("应去掉目录外层空白", got, err)
	}
}

func TestAutomationSettingsLegacyOutputDirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "automation.json")
	for n := 72; n <= 91; n++ {
		raw := "strm/" + strings.Repeat("剧", n)
		data := fmt.Sprintf(`{"generation":{"baseUrl":"http://nas:8115","outputDir":%q}}`, raw)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got, resolveErr := ResolveOutputDirectory(root, raw)
		store, loadErr := NewAutomationStore(file, root, "")
		if n > 90 {
			if resolveErr == nil || loadErr == nil {
				t.Fatal("超过 255 字节且超过 90 字符的目录必须拒绝")
			}
			continue
		}
		if resolveErr != nil || loadErr != nil || got != filepath.Join(root, filepath.FromSlash(raw)) || store.Value().Generation.OutputDir != raw {
			t.Fatalf("应原样加载旧配置中的 %d 字目录，解析错误 %v，加载错误 %v", n, resolveErr, loadErr)
		}
	}
}

func TestAutomationParentPathPersistenceAndAccountChange(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "automation.json")
	store, err := NewAutomationStore(file, dir, "http://nas:8115")
	if err != nil {
		t.Fatal(err)
	}
	primary := "main"
	store.PrimaryID = func() string { return primary }
	settings := store.Value()
	settings.ParentCID, settings.ParentPath = "12", "/资源/电影"
	if err := store.Save(settings); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewAutomationStore(file, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Value(); got.ParentCID != "12" || got.ParentPath != "/资源/电影" {
		t.Fatalf("lost parent selection: %+v", got)
	}
	primary = "replacement"
	if got := store.Value(); got.AccountID != primary || got.ParentCID != "" || got.ParentPath != "" {
		t.Fatalf("retained old account directory: %+v", got)
	}
	if err := store.Save(settings); err == nil {
		t.Fatal("accepted stale account selection")
	}
	settings = store.Value()
	settings.ParentCID, settings.ParentPath = "0", "/stale"
	if err := store.Save(settings); err != nil {
		t.Fatal(err)
	}
	if got := store.Value(); got.ParentPath != "/" {
		t.Fatalf("root path = %q", got.ParentPath)
	}
}

func TestShareSettingsRootDoesNotChangeMonitorDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "automation.json")
	store, err := NewAutomationStore(file, dir, "http://nas:8115")
	if err != nil {
		t.Fatal(err)
	}
	primary := "main"
	store.PrimaryID = func() string { return primary }
	settings := store.Value()
	settings.ParentCID, settings.ParentPath = "12", "/monitor-staging"
	if err := store.Save(settings); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"main", "replacement"} {
		primary = id
		share := store.ShareValue()
		if share.AccountID != id || share.ParentCID != "0" || share.ParentPath != "/" {
			t.Fatalf("share needs directory confirmation: %+v", share)
		}
		share.ParentCID, share.ParentPath = "999", "/ignored"
		share.FixedSharePassword = "abcd"
		if err := store.SaveShare(share); err != nil {
			t.Fatal(err)
		}
		reopened, err := NewAutomationStore(file, dir, "")
		if err != nil {
			t.Fatal(err)
		}
		stored := reopened.Value()
		if stored.AccountID != "main" || stored.ParentCID != "12" || stored.ParentPath != "/monitor-staging" || stored.FixedSharePassword != "abcd" {
			t.Fatalf("share save changed monitor ownership or lost options: %+v", stored)
		}
		if id == "replacement" && store.Value().ParentCID != "" {
			t.Fatal("monitor directory followed replacement account")
		}
	}
	stale := store.ShareValue()
	stale.AccountID = "main"
	if err := store.SaveShare(stale); err == nil {
		t.Fatal("accepted a stale share account")
	}
	store.ValidateAccount = func(string) error { return generationInputError("主账号未登录") }
	if err := store.SaveShare(store.ShareValue()); err == nil {
		t.Fatal("root default bypassed account validation")
	}
}
