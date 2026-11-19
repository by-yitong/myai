package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupMemoryDir(t *testing.T) {
	t.Helper()
	t.Setenv("MEMORY_DIR", t.TempDir())
	if err := initMemory(); err != nil {
		t.Fatalf("initMemory: %v", err)
	}
}

func TestDefaultCoreHasFiveSections(t *testing.T) {
	setupMemoryDir(t)
	core := readCore()
	for _, title := range coreSections {
		if !strings.Contains(core, "# "+title) {
			t.Fatalf("core.md 缺少区块 # %s\n%s", title, core)
		}
	}
	if got := readCoreSection("我是谁"); !strings.Contains(got, "性格不预设") {
		t.Fatalf("我是谁缺少出生说明书: %q", got)
	}
	if got := readCoreSection("最近"); got != "" {
		t.Fatalf("最近区块初始应为空: %q", got)
	}
}

func TestUpdateCoreSection(t *testing.T) {
	setupMemoryDir(t)
	if err := updateCoreSection("最近", "主人说明天要去爬山"); err != nil {
		t.Fatalf("updateCoreSection: %v", err)
	}
	if got := readCoreSection("最近"); got != "主人说明天要去爬山" {
		t.Fatalf("最近区块未更新: %q", got)
	}
	if got := readCoreSection("在忙什么"); got != "" {
		t.Fatalf("相邻区块不应被波及: %q", got)
	}
	if err := updateCoreSection("最近", "改成第二版\n第二行"); err != nil {
		t.Fatalf("updateCoreSection: %v", err)
	}
	if got := readCoreSection("最近"); !strings.Contains(got, "第二版") || !strings.Contains(got, "第二行") {
		t.Fatalf("最近区块二次更新失败: %q", got)
	}
	if got := readCoreSection("在忙什么"); got != "" {
		t.Fatalf("在忙什么不应被波及: %q", got)
	}
	if err := updateCoreSection("不存在的区块", "追加内容"); err != nil {
		t.Fatalf("updateCoreSection append: %v", err)
	}
	if got := readCoreSection("不存在的区块"); got != "追加内容" {
		t.Fatalf("缺失区块应被追加: %q", got)
	}
}

func TestUpdateCoreSectionReplacesUntilNextHeading(t *testing.T) {
	setupMemoryDir(t)
	if err := os.WriteFile(corePath(), []byte("# 我是谁\n\n旧内容A\n旧内容B\n\n# 我的主人\n\n老王\n"), 0o644); err != nil {
		t.Fatalf("write core: %v", err)
	}
	if err := updateCoreSection("我是谁", "新版内容"); err != nil {
		t.Fatalf("updateCoreSection: %v", err)
	}
	if got := readCoreSection("我是谁"); got != "新版内容" {
		t.Fatalf("我是谁未整体替换: %q", got)
	}
	if got := readCoreSection("我的主人"); got != "老王" {
		t.Fatalf("我的主人被误改: %q", got)
	}
	if strings.Contains(readCore(), "旧内容A") {
		t.Fatalf("旧内容残留:\n%s", readCore())
	}
}

func TestInitStoreCreatesTables(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "test.db"))
	if err := initStore(); err != nil {
		t.Fatalf("initStore: %v", err)
	}
	for _, table := range []string{"memories", "sessions", "outbox", "todos", "schedules"} {
		if !db.Migrator().HasTable(table) {
			t.Fatalf("缺少表 %s", table)
		}
	}
}
