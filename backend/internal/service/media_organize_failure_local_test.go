package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMediaAttachmentRetryUsesStoredNFO(t *testing.T) {
	for _, scenario := range []string{"冲突改名", "同内容异时"} {
		t.Run(scenario, func(t *testing.T) {
			duplicate := scenario == "同内容异时"
			s, metadata, _, rule := newMediaOrganizeTest(t)
			metadata.items = nil
			rule.Failure = t.TempDir()
			rule, err := s.SaveRule(rule)
			if err != nil {
				t.Fatal(err)
			}
			const video = "Unknown.S01E01.mkv"
			const nfo = "Unknown.S01E01(1).nfo"
			const keeper = "Unknown.S01E01.nfo"
			mediaTestFile(t, rule.Source, video, "video")
			mediaTestFile(t, rule.Source, keeper, "keeper")
			mediaTestFile(t, rule.Source, nfo, "second")
			existing := "before"
			if duplicate {
				existing = "second"
			}
			mediaTestFile(t, rule.Failure, nfo, existing)
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(filepath.Join(rule.Failure, nfo), old, old); err != nil {
				t.Fatal(err)
			}
			first := mediaFailureScan(t, s, rule, "manual")
			index := slices.IndexFunc(first.Entries, func(e MediaOrganizeEntry) bool { return e.File.ID == nfo })
			if index < 0 {
				t.Fatal("应扫描到来源附件", first.Entries)
			}
			entry := first.Entries[index]
			failure := entry.Failure
			if failure == nil || failure.State != "stored" || failure.LocalIdentity == "" || failure.RelativePath == "" ||
				duplicate && (failure.LocalModified == 0 || failure.LocalModified == entry.Modified || failure.LocalIdentity == entry.LocalIdentity) ||
				!duplicate && failure.RelativePath == nfo {
				t.Fatal("附件必须记录实际隔离身份", entry, failure)
			}
			if _, err := s.Retry(first.ID, MediaOrganizeCorrection{FileID: video, Kind: "tv", TMDBID: 42}); err != nil {
				t.Fatal(err)
			}
			retry, err := s.Snapshot(first.ID)
			if err != nil {
				t.Fatal(err)
			}
			mediaTestProcess(t, s, &retry, "retry")
			if retry.Status != "completed" || !slices.ContainsFunc(retry.Entries, func(e MediaOrganizeEntry) bool {
				return e.File.ID == nfo && e.Status == "done" && e.Result != nil && e.Result.Action == "attachment_kept"
			}) {
				t.Fatal("主视频纠正后应完成隔离附件回收", retry.Entries)
			}
			if _, err := os.Stat(filepath.Join(rule.Failure, failure.RelativePath)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("实际隔离的附件仍在失败目录", err)
			}
			if !duplicate {
				if body, err := os.ReadFile(filepath.Join(rule.Failure, nfo)); err != nil || string(body) != "before" {
					t.Fatal("原同名附件不应被回收", string(body), err)
				}
			}
			index = slices.IndexFunc(retry.Entries, func(e MediaOrganizeEntry) bool { return e.File.ID == keeper && e.Status == "done" })
			if index < 0 {
				t.Fatal("原名附件未完成整理", retry.Entries)
			}
			if body, err := os.ReadFile(retry.Entries[index].Target); err != nil || string(body) != "keeper" {
				t.Fatal("目标应保留原名附件内容", string(body), err)
			}
		})
	}
}

func TestMediaFailureLocalDuplicateRestartAndRetry(t *testing.T) {
	s, metadata, store, rule := newMediaOrganizeTest(t)
	metadata.items = nil
	rule.Failure = t.TempDir()
	rule, err := s.SaveRule(rule)
	if err != nil {
		t.Fatal(err)
	}
	const name = "season/Unknown.S01E01.mkv"
	body := strings.Repeat("两份内容相同", 50000)
	mediaTestFile(t, rule.Source, name, body)
	mediaTestFile(t, rule.Failure, name, body)
	retained := filepath.Join(rule.Failure, name)
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(retained, old, old); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(retained)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := mediaLocalFileIdentityKey(retained, info)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.Start(rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	mediaTestProcess(t, s, &run, "auto")
	e := run.Entries[0]
	if e.Failure == nil || e.Failure.LocalIdentity != identity || e.LocalIdentity == identity ||
		e.Failure.LocalModified != info.ModTime().UnixNano() || e.Failure.RelativePath != name ||
		e.Failure.State != "stored" || e.Failure.Message != "" || filepath.Clean(e.Result.Target) != retained {
		t.Fatal("同内容隔离必须使用已存在文件的身份和时间", e, e.Failure)
	}
	if _, err := os.Stat(filepath.Join(rule.Source, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("重复来源尚未删除", err)
	}
	restarted, err := NewMediaOrganizer(store, s.metadata, s.templates, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Retry(run.ID, MediaOrganizeCorrection{FileID: name, Kind: "tv", TMDBID: 42}); err != nil {
		t.Fatal(err)
	}
	retry, err := restarted.Snapshot(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	mediaTestProcess(t, restarted, &retry, "retry")
	if data, err := os.ReadFile(retry.Entries[0].Target); err != nil || string(data) != body || retry.Entries[0].Status != "done" {
		t.Fatal("重启后应从保留文件恢复", retry.Entries[0], err)
	}
}

func TestMediaFailureLocalDuplicateCheckpointGuards(t *testing.T) {
	for _, scenario := range []string{"checkpoint", "source", "target", "resume", "different-tail"} {
		t.Run(scenario, func(t *testing.T) {
			body := strings.Repeat("a", 300000)
			files, e := mediaLocalMoveFixture(t, body)
			e.Failure = &MediaOrganizeFailure{State: "moving", RelativePath: e.Relative}
			source, target := filepath.Join(files.rule.Source, e.File.ID), filepath.Join(files.rule.Target, e.Relative)
			if scenario == "different-tail" {
				body = body[:len(body)-1] + "b"
			}
			mediaTestFile(t, files.rule.Target, e.Relative, body)
			interrupted := errors.New("模拟检查点中断")
			called := false
			files.localCheckpoint = func(actual MediaOrganizeEntry, identity string) error {
				called = true
				if _, err := os.Stat(source); err != nil || identity == "" || identity == e.LocalIdentity {
					t.Fatal("必须先记录保留身份，再删来源", err)
				}
				actual.Failure.LocalIdentity = identity
				if scenario == "checkpoint" || scenario == "resume" {
					return interrupted
				}
				replaced := source
				if scenario == "target" {
					replaced = target
				}
				before, err := os.Stat(replaced)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(replaced, replaced+".original"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(replaced, []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
				return os.Chtimes(replaced, before.ModTime(), before.ModTime())
			}
			err := files.move(context.Background(), e)
			if err == nil || called == (scenario == "different-tail") {
				t.Fatal("内容不同、身份变化或检查点失败均不得删源", called, err)
			}
			if _, err := os.Stat(source); err != nil {
				t.Fatal("原位置应保留文件", err)
			}
			if scenario == "resume" {
				files.localCheckpoint = nil
				if err := files.move(context.Background(), e); err != nil {
					t.Fatal("已确认保留身份后应能继续", err)
				}
				if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("恢复后来源应消失", err)
				}
			}
		})
	}
}

func TestMediaFailureLocalPathGuards(t *testing.T) {
	files, e := mediaLocalMoveFixture(t, "source")
	e.Failure = &MediaOrganizeFailure{State: "moving"}
	e.Relative = e.File.ID
	files.rule.Target = files.rule.Source
	if err := files.move(context.Background(), e); err == nil {
		t.Fatal("同路径不能去重")
	}
	files.rule.Failure, files.rule.Target = files.rule.Source, t.TempDir()
	e.Failure = &MediaOrganizeFailure{State: "stored", RelativePath: "../outside.strm", LocalIdentity: e.LocalIdentity}
	if err := files.move(context.Background(), e); !errors.Is(err, ErrMediaOrganizeInput) {
		t.Fatal("不得读取隔离目录之外的文件", err)
	}
	if data, err := os.ReadFile(filepath.Join(files.rule.Source, e.File.ID)); err != nil || string(data) != "source" {
		t.Fatal("路径异常不得删除来源", err)
	}
}

func TestMediaFailureLocalConflictLimitPreservesSources(t *testing.T) {
	s, metadata, _, rule := newMediaOrganizeTest(t)
	metadata.items = nil
	rule.Failure = t.TempDir()
	rule, err := s.SaveRule(rule)
	if err != nil {
		t.Fatal(err)
	}
	const name = "Unknown.S01E01"
	mediaTestFile(t, rule.Source, name+".mkv", "source")
	mediaTestFile(t, rule.Source, name+".ass", "subtitle")
	if err := os.Mkdir(filepath.Join(rule.Failure, name+".mkv"), 0755); err != nil {
		t.Fatal(err)
	}
	for n := 2; n <= 200; n++ {
		mediaTestFile(t, rule.Failure, fmt.Sprintf("%s (冲突 %d).mkv", name, n), "occupied")
	}
	run := mediaFailureScan(t, s, rule, "manual")
	if run.Entries[0].Failure == nil || run.Entries[0].Failure.State != "pending" || !strings.Contains(run.Entries[0].Failure.Message, "冲突文件名") {
		t.Fatal("目录不能被当作重复文件，冲突名耗尽应明确提示", run)
	}
	for suffix, want := range map[string]string{".mkv": "source", ".ass": "subtitle"} {
		if data, err := os.ReadFile(filepath.Join(rule.Source, name+suffix)); err != nil || string(data) != want {
			t.Fatal("隔离失败必须保留主视频和附件", suffix, err)
		}
	}
}
