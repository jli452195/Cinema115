package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"strm115/backend/internal/mediaquality"
)

const mediaQualityPolicySchema = `CREATE TABLE IF NOT EXISTS media_quality_policy (
id INTEGER PRIMARY KEY CHECK(id=1),
revision INTEGER NOT NULL CHECK(revision>0),
policy_json TEXT NOT NULL
);`

var ErrMediaQualityRevision = errors.New("媒体评分配置已修改，请重新读取后保存")

func (s *Store) MediaQualityPolicy(ctx context.Context) (mediaquality.Policy, int64, error) {
	var revision int64
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT revision,policy_json FROM media_quality_policy WHERE id=1`).Scan(&revision, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return mediaquality.DefaultPolicy(), 0, nil
	}
	if err != nil {
		return mediaquality.Policy{}, 0, fmt.Errorf("读取媒体评分配置: %w", err)
	}
	var policy mediaquality.Policy
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return mediaquality.Policy{}, 0, fmt.Errorf("解码媒体评分配置: %w", err)
	}
	engine, err := mediaquality.Compile(policy)
	if err != nil {
		return mediaquality.Policy{}, 0, fmt.Errorf("校验已保存的媒体评分配置: %w", err)
	}
	return engine.Policy(), revision, nil
}

// SaveMediaQualityPolicy 原子核对配置版本，允许保存响应丢失后重试同一配置。
func (s *Store) SaveMediaQualityPolicy(ctx context.Context, policy mediaquality.Policy, expected int64) (int64, error) {
	if expected < 0 || expected >= 1<<53-1 {
		return 0, fmt.Errorf("媒体评分配置版本无效")
	}
	engine, err := mediaquality.Compile(policy)
	if err != nil {
		return 0, fmt.Errorf("校验媒体评分配置: %w", err)
	}
	raw, err := json.Marshal(engine.Policy())
	if err != nil {
		return 0, fmt.Errorf("编码媒体评分配置: %w", err)
	}
	var revision int64
	err = s.db.QueryRowContext(ctx, `INSERT INTO media_quality_policy(id,revision,policy_json)
SELECT 1, :next, :policy WHERE :expected=0 OR EXISTS (SELECT 1 FROM media_quality_policy WHERE id=1)
ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,policy_json=excluded.policy_json
WHERE media_quality_policy.revision=:expected RETURNING revision`,
		sql.Named("next", expected+1), sql.Named("policy", string(raw)), sql.Named("expected", expected)).Scan(&revision)
	if err == nil {
		return revision, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("保存媒体评分配置: %w", err)
	}
	var current string
	err = s.db.QueryRowContext(ctx, `SELECT revision,policy_json FROM media_quality_policy WHERE id=1`).Scan(&revision, &current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("核对已保存的媒体评分配置: %w", err)
	}
	if err == nil && revision == expected+1 && current == string(raw) {
		return revision, nil
	}
	return 0, ErrMediaQualityRevision
}
