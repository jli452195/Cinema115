package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"strm115/backend/internal/mediaquality"
)

func TestMediaQualityPolicyPersistsWithRevision(t *testing.T) {
	store, path := testStore(t)
	ctx := context.Background()
	policy, revision, err := store.MediaQualityPolicy(ctx)
	if err != nil || revision != 0 || !reflect.DeepEqual(policy, mediaquality.DefaultPolicy()) {
		t.Fatalf("初始评分配置或版本错误: %+v %d %v", policy, revision, err)
	}
	if _, err := store.SaveMediaQualityPolicy(ctx, policy, 1); !errors.Is(err, ErrMediaQualityRevision) {
		t.Fatalf("不存在的评分配置不能用非零版本写入: %v", err)
	}
	policy.Groups[0].Weight = 0
	if revision, err := store.SaveMediaQualityPolicy(ctx, policy, 0); err != nil || revision != 1 {
		t.Fatalf("首次保存: %d %v", revision, err)
	}
	if revision, err := store.SaveMediaQualityPolicy(ctx, policy, 0); err != nil || revision != 1 {
		t.Fatalf("重试上一次保存: %d %v", revision, err)
	}
	changed := mediaquality.DefaultPolicy()
	changed.Groups[0].Weight = 1
	if _, err := store.SaveMediaQualityPolicy(ctx, changed, 0); !errors.Is(err, ErrMediaQualityRevision) {
		t.Fatalf("旧版本覆盖了已保存配置: %v", err)
	}
	if revision, err := store.SaveMediaQualityPolicy(ctx, changed, 1); err != nil || revision != 2 {
		t.Fatalf("保存更新版本: %d %v", revision, err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	policy, revision, err = reopened.MediaQualityPolicy(ctx)
	compiled, compileErr := mediaquality.Compile(changed)
	if compileErr != nil {
		t.Fatal(compileErr)
	}
	if err != nil || revision != 2 || !reflect.DeepEqual(policy, compiled.Policy()) {
		t.Fatalf("重新打开后评分配置或版本错误: %+v %d %v", policy, revision, err)
	}
}
