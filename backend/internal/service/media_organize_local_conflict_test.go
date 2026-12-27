package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMediaLocalTargetConflictSettings(t *testing.T) {
	s, _, _, rule := newMediaOrganizeTest(t)
	rule.TargetConflict = "delete"
	if _, err := s.SaveRule(rule); !errors.Is(err, ErrMediaOrganizeInput) {
		t.Fatal("应拒绝未知策略", err)
	}
	cloud, _, drive := newMediaCleanupCloud(t)
	cd2, _, _, _, mount := newMediaCD2Organizer(t)
	for organizer, rule := range map[*MediaOrganizer]MediaOrganizeRule{cloud: drive, cd2: mount} {
		rule.TargetConflict, rule.DeleteDuplicates = "delete_source", true
		saved, err := organizer.SaveRule(rule)
		if err != nil || saved.TargetConflict != "" || !saved.DeleteDuplicates {
			t.Fatal("网盘仅使用原有去重开关", saved, err)
		}
	}
}

func TestMediaLocalTargetConflictCompletion(t *testing.T) {
	for _, tc := range []struct{ policy, action, message string }{
		{"delete_same", "duplicate", "内容一致，已删除来源重复文件"},
		{"delete_source", "target_exists", "目标已存在，已删除来源文件"},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			s, db, _ := newMediaSQLiteTest(t)
			_, metadata, _, rule := newMediaOrganizeTest(t)
			s.metadata, rule.ID = metadata, ""
			rule, err := s.SaveRule(rule)
			if err != nil {
				t.Fatal(err)
			}
			const video = "Work.S01E01.mkv"
			const sub = "Work.S01E01.chs.ass"
			const extra = "Work.S01E01.cht.ass"
			const nfo = "Work.S01E01.nfo"
			bodies := map[string]string{video: strings.Repeat("a", 300000), sub: "简体", extra: "繁体", nfo: "资料"}
			for name, body := range bodies {
				mediaTestFile(t, rule.Source, name, body)
			}
			preview, err := s.Start(rule.ID)
			if err != nil {
				t.Fatal(err)
			}
			mediaTestProcess(t, s, &preview, "scan")
			for _, entry := range preview.Entries {
				name := entry.File.Name
				if name != extra {
					if tc.policy == "delete_source" {
						bodies[name] = "保留原目标"
					}
					mediaTestFile(t, rule.Target, entry.Relative, bodies[name])
				}
			}
			mediaTestProcess(t, s, &preview, "execute")
			if preview.Entries[0].Status != "conflict" {
				t.Fatal("默认策略须保留来源", preview.Entries)
			}
			rule.TargetConflict = tc.policy
			rule, err = s.SaveRule(rule)
			if err != nil || rule.TargetConflict != tc.policy {
				t.Fatal(rule, err)
			}
			run := mediaFailureScan(t, s, rule, "manual")
			if len(run.Entries) != len(bodies) || run.Status != "completed" {
				t.Fatal("主文件与附件均应完成", run.Entries)
			}
			for _, e := range run.Entries {
				if e.Status != "done" || e.Result == nil || e.Failure != nil {
					t.Fatal(e)
				}
				if (e.File.Name == video || e.File.Name == sub) && (e.Result.Action != tc.action || e.Result.Message != tc.message) {
					t.Fatal("删除动作及文案错误", e.Result)
				}
				if _, err := os.Lstat(filepath.Join(rule.Source, e.File.ID)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("来源仍存在", e, err)
				}
				if body, err := os.ReadFile(e.Target); err != nil || string(body) != bodies[e.File.Name] {
					t.Fatal("已有目标不可覆盖，缺失字幕应移入", e, err)
				}
			}
			history := mediaHistoryTest(t, s, "", "", 1)
			if history.Total != 1 || history.Items[0].Status != "done" || history.Items[0].Action != tc.action || history.Items[0].Message != tc.message {
				t.Fatal("完成后应收敛旧失败并保留操作说明", history)
			}
			rows, err := db.LoadMediaOrganizeReferences(context.Background(), rule.ID, []string{"."}, nil, false)
			if err != nil || len(rows) != 1 {
				t.Fatal("缺少持久化目标映射", err, rows)
			}
			stored, err := mediaDecodeStoredRun(rows[0])
			if err != nil || len(stored.Entries) != 1 {
				t.Fatal(err, stored)
			}
			if proof, ok := mediaPrimaryCompletion(stored.Entries[0]); !ok || proof.Action != tc.action || proof.At.IsZero() || proof.Target != run.Entries[0].Target {
				t.Fatal("缺少主视频完成证据", proof)
			}
		})
	}
}

func TestMediaLocalSubtitleConflictSurvivesOrphanCleanup(t *testing.T) {
	for _, grace := range []int{0, 60} {
		t.Run(strconv.Itoa(grace), func(t *testing.T) {
			s, metadata, store, rule := newMediaOrganizeTest(t)
			rule.TargetConflict, rule.AttachmentCleanupEnabled, rule.AttachmentGraceSeconds = "delete_same", true, grace
			rule, err := s.SaveRule(rule)
			if err != nil {
				t.Fatal(err)
			}
			const video, sub = "Work.S01E01.mkv", "Work.S01E01.srt"
			mediaTestFile(t, rule.Source, video, "video")
			mediaTestFile(t, rule.Source, sub, "old")
			mediaOrphanScan(t, s, rule)
			mediaTestFile(t, rule.Source, video, "video")
			mediaTestFile(t, rule.Source, sub, "new")
			run := mediaOrphanScan(t, s, rule)
			if len(run.Entries) != 2 || run.Entries[0].Result == nil || run.Entries[0].Result.Action != "duplicate" ||
				run.Entries[1].ResultCode != mediaSubtitleCollisionCode {
				t.Fatal("主视频去重后应保留内容不同的字幕", run.Entries)
			}
			if _, err := os.Stat(filepath.Join(rule.Source, video)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("主视频来源应已删除", err)
			}
			s, err = NewMediaOrganizer(store, metadata, s.templates, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			s.monitorOptions.now = func() time.Time { return now }
			mediaTestFile(t, rule.Source, "orphan.srt", "other")
			full := filepath.Join(rule.Source, sub)
			for range 3 {
				mediaOrphanScan(t, s, rule)
				if body, err := os.ReadFile(full); err != nil || string(body) != "new" {
					t.Fatal("冲突字幕不得随孤儿清理删除", err)
				}
				now = now.Add(time.Hour)
			}
			if _, err := os.Stat(filepath.Join(rule.Source, "orphan.srt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("无关孤儿字幕仍应按期清理", err)
			}
			// 同名、同大小、同修改时间的另一份文件不继承旧冲突。
			if err := os.Rename(full, filepath.Join(t.TempDir(), sub)); err != nil {
				t.Fatal(err)
			}
			mediaTestFile(t, rule.Source, sub, "alt")
			modified := time.Unix(0, run.Entries[1].Modified)
			if err := os.Chtimes(full, modified, modified); err != nil {
				t.Fatal(err)
			}
			mediaOrphanScan(t, s, rule)
			if grace > 0 {
				if _, err := os.Stat(full); err != nil {
					t.Fatal("替换文件应重新计时", err)
				}
				now = now.Add(time.Hour)
				mediaOrphanScan(t, s, rule)
			}
			if _, err := os.Stat(full); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("替换文件到期后应正常清理", err)
			}
		})
	}
}

func TestMediaLocalTargetConflictGuards(t *testing.T) {
	for _, scenario := range []string{"异长", "尾块不同", "同路径", "目录", "符号链接", "同内容硬链接", "删源硬链接", "来源替换", "目标替换", "隔离"} {
		t.Run(scenario, func(t *testing.T) {
			body := strings.Repeat("a", 300000)
			files, e := mediaLocalMoveFixture(t, body)
			files.rule.TargetConflict = "delete_source"
			source := filepath.Join(files.rule.Source, e.File.ID)
			target := filepath.Join(files.rule.Target, e.Relative)
			switch scenario {
			case "异长", "尾块不同", "隔离":
				if scenario == "隔离" {
					e.Failure = &MediaOrganizeFailure{State: "moving"}
				} else {
					files.rule.TargetConflict = "delete_same"
				}
				if scenario == "尾块不同" {
					body = body[:len(body)-1] + "b"
				} else {
					body = "不同"
				}
				mediaTestFile(t, files.rule.Target, e.Relative, body)
			case "同路径":
				files.rule.Target, e.Relative = files.rule.Source, e.File.ID
			case "目录":
				if err := os.Mkdir(target, 0755); err != nil {
					t.Fatal(err)
				}
			case "符号链接":
				if err := os.Symlink(source, target); err != nil {
					t.Skip(err)
				}
			case "同内容硬链接", "删源硬链接":
				if scenario == "同内容硬链接" {
					files.rule.TargetConflict = "delete_same"
				}
				if err := os.Link(source, target); err != nil {
					t.Fatal(err)
				}
			case "来源替换", "目标替换":
				mediaTestFile(t, files.rule.Target, e.Relative, body)
				files.localCheckpoint = func(MediaOrganizeEntry, string) error {
					full := target
					if scenario == "来源替换" {
						full = source
					}
					if err := os.Rename(full, full+".old"); err != nil {
						return err
					}
					return os.WriteFile(full, []byte(body), 0644)
				}
			}
			ctx := context.Background()
			precheck := files.conflict(ctx, e)
			err := files.move(ctx, e)
			if scenario == "删源硬链接" {
				if precheck != nil || !errors.Is(err, errMediaTargetExistsDeleted) {
					t.Fatal(precheck, err)
				}
				if data, err := os.ReadFile(target); err != nil || string(data) != body {
					t.Fatal("必须保留独立目标链接", err)
				}
				if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("来源硬链接应删除", err)
				}
				return
			}
			if (scenario == "目录" || scenario == "符号链接" || scenario == "同路径") && !errors.Is(precheck, errMediaTargetExists) {
				t.Fatal("预检应拒绝不安全的目标", precheck)
			}
			if !strings.HasSuffix(scenario, "替换") && !errors.Is(err, errMediaTargetExists) {
				t.Fatal("必须返回目标冲突", err)
			}
			if _, statErr := os.Lstat(source); statErr != nil || err == nil {
				t.Fatal("核验失败必须保留来源", statErr, err)
			}
		})
	}
}
