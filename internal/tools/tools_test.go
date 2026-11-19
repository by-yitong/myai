package tools

import (
	"encoding/json"
	"myai/internal/reflection"
	"myai/internal/store"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupTestDB(t *testing.T) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "test.db"))
	if err := store.Init(); err != nil {
		t.Fatalf("store.Init: %v", err)
	}
}

func TestRunMyToolUnknownAndInvalid(t *testing.T) {
	setupTestDB(t)
	if got := Run("no_such_tool", "{}"); got != `{"error":"unknown tool"}` {
		t.Fatalf("未知工具返回错误: %s", got)
	}
	if got := Run("note", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 返回错误: %s", got)
	}
	if got := Run("note", `{"type":"教训"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 content 返回错误: %s", got)
	}
	if got := Run("note", `{"type":"教训","content":"x","follow_up_at":"not-a-time"}`); got != `{"error":"invalid follow_up_at"}` {
		t.Fatalf("坏 follow_up_at 返回错误: %s", got)
	}
	if got := Run("memory_search", `{}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 query 返回错误: %s", got)
	}
}

func TestRunMyToolNoteAndSearch(t *testing.T) {
	setupTestDB(t)
	out := Run("note", `{"type":"偏好","content":"主人喜欢清淡口味","tags":"饮食"}`)
	var created struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil || created.ID == 0 {
		t.Fatalf("note 返回异常: %s err=%v", out, err)
	}

	var m store.Memory
	if err := store.DB().First(&m, created.ID).Error; err != nil {
		t.Fatalf("note 未落库: %v", err)
	}
	if m.Source != "self" || m.Status != "active" || m.Type != "偏好" {
		t.Fatalf("note 字段不符: %+v", m)
	}

	future := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	out = Run("note", `{"type":"决定","content":"下周陪主人体检","follow_up_at":"`+future+`"}`)
	var second struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &second); err != nil || second.ID == 0 {
		t.Fatalf("note 带到期时间返回异常: %s", out)
	}

	out = Run("memory_search", `{"query":"口味"}`)
	var hits []map[string]any
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatalf("memory_search 返回非 JSON 数组: %s", out)
	}
	if len(hits) != 1 {
		t.Fatalf("memory_search 应命中 1 条,得到 %d: %s", len(hits), out)
	}
	for _, key := range []string{"id", "type", "source", "content", "tags", "created_at"} {
		if _, ok := hits[0][key]; !ok {
			t.Fatalf("memory_search 结果缺字段 %s: %s", key, out)
		}
	}

	out = Run("memory_search", `{"query":"体检"}`)
	if !strings.Contains(out, "下周陪主人体检") {
		t.Fatalf("memory_search 未命中到期条目: %s", out)
	}

	if out := Run("memory_search", `{"query":"不存在的词"}`); out != "[]" {
		t.Fatalf("未命中应返回空数组: %s", out)
	}
}

func TestExtractJSON(t *testing.T) {
	cases := map[string]string{
		`{"a":1}`:                    `{"a":1}`,
		"```json\n{\"a\":1}\n```":    `{"a":1}`,
		"好的:{\"a\":1} 以上。":           `{"a":1}`,
		"  \n```\n{\"a\":1}\n```\n ": `{"a":1}`,
	}
	for in, want := range cases {
		if got := reflection.ExtractJSON(in); got != want {
			t.Fatalf("reflection.ExtractJSON(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetMemoryStatusAndClearFollowUps(t *testing.T) {
	setupTestDB(t)
	m := &store.Memory{Type: "决定", Source: "master", Content: "旧决定", Status: "active"}
	if err := store.CreateMemory(m); err != nil {
		t.Fatalf("store.CreateMemory: %v", err)
	}
	future := time.Now().Add(time.Hour)
	m2 := &store.Memory{Type: "事实", Source: "self", Content: "到期的事", Status: "active", FollowUpAt: &future}
	if err := store.CreateMemory(m2); err != nil {
		t.Fatalf("store.CreateMemory: %v", err)
	}

	newID := uint(99)
	if err := store.SetMemoryStatus(m.ID, "merged", &newID); err != nil {
		t.Fatalf("store.SetMemoryStatus: %v", err)
	}
	var got store.Memory
	store.DB().First(&got, m.ID)
	if got.Status != "merged" || got.SupersededBy == nil || *got.SupersededBy != newID {
		t.Fatalf("merged 未落对: %+v", got)
	}

	due, err := store.DueMemories(time.Now().Add(2 * time.Hour))
	if err != nil || len(due) != 1 {
		t.Fatalf("store.DueMemories 应命中 1 条: %v %v", due, err)
	}
	if err := store.ClearFollowUps([]uint{due[0].ID}); err != nil {
		t.Fatalf("store.ClearFollowUps: %v", err)
	}
	store.DB().First(&got, due[0].ID)
	if got.FollowUpAt != nil {
		t.Fatalf("follow_up_at 未清空: %+v", got)
	}
}

func TestOutboxBudgetCount(t *testing.T) {
	setupTestDB(t)
	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	if err := store.AddOutbox("已发的话", &now); err != nil {
		t.Fatalf("store.AddOutbox: %v", err)
	}
	if err := store.AddOutbox("昨天发的", &yesterday); err != nil {
		t.Fatalf("store.AddOutbox: %v", err)
	}
	if err := store.AddOutbox("还没发的", nil); err != nil {
		t.Fatalf("store.AddOutbox: %v", err)
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if n := store.CountOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour)); n != 1 {
		t.Fatalf("今天已发送应为 1 条,得到 %d", n)
	}
	pending, err := store.PendingOutbox()
	if err != nil || len(pending) != 1 || pending[0].Content != "还没发的" {
		t.Fatalf("store.PendingOutbox 应命中未发送的老话: %+v %v", pending, err)
	}
}

func TestRunSkillTools(t *testing.T) {
	t.Setenv("SKILL_DIR", filepath.Join(t.TempDir(), "skills"))

	if got := Run("read_skill", `{}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 name 返回错误: %s", got)
	}
	if got := Run("read_skill", `{"name":"不存在"}`); got != `{"error":"skill not found"}` {
		t.Fatalf("未知技能返回错误: %s", got)
	}
	if got := Run("skill_save", `{"name":"早报"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 content 返回错误: %s", got)
	}

	out := Run("skill_save", `{"name":"早报","description":"早安播报的做法","content":"先问候,再报今天第一件事"}`)
	var saved struct {
		OK   string `json:"ok"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(out), &saved); err != nil || saved.OK != "true" || saved.Name != "早报" {
		t.Fatalf("skill_save 返回异常: %s", out)
	}

	out = Run("read_skill", `{"name":"早报"}`)
	var loaded struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(out), &loaded); err != nil || loaded.Content != "先问候,再报今天第一件事" {
		t.Fatalf("read_skill 读不到刚存的技能: %s", out)
	}

	out = Run("skill_save", `{"name":"早报","content":"新版做法"}`)
	if !strings.Contains(out, `"ok":"true"`) {
		t.Fatalf("同名覆盖应成功: %s", out)
	}
	out = Run("read_skill", `{"name":"早报"}`)
	if !strings.Contains(out, "新版做法") {
		t.Fatalf("覆盖后应读到新正文: %s", out)
	}

	if got := Run("skill_delete", `{"name":"早报"}`); got != `{"ok":"true"}` {
		t.Fatalf("skill_delete 失败: %s", got)
	}
	if got := Run("skill_delete", `{"name":"早报"}`); got != `{"error":"skill not found"}` {
		t.Fatalf("重复删除返回错误: %s", got)
	}
}
