package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupTestDB(t *testing.T) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "test.db"))
	if err := initStore(); err != nil {
		t.Fatalf("initStore: %v", err)
	}
}

func TestRunMyToolUnknownAndInvalid(t *testing.T) {
	setupTestDB(t)
	if got := runMyTool("no_such_tool", "{}"); got != `{"error":"unknown tool"}` {
		t.Fatalf("未知工具返回错误: %s", got)
	}
	if got := runMyTool("note", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 返回错误: %s", got)
	}
	if got := runMyTool("note", `{"type":"教训"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 content 返回错误: %s", got)
	}
	if got := runMyTool("note", `{"type":"教训","content":"x","follow_up_at":"not-a-time"}`); got != `{"error":"invalid follow_up_at"}` {
		t.Fatalf("坏 follow_up_at 返回错误: %s", got)
	}
	if got := runMyTool("memory_search", `{}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 query 返回错误: %s", got)
	}
}

func TestRunMyToolNoteAndSearch(t *testing.T) {
	setupTestDB(t)
	out := runMyTool("note", `{"type":"偏好","content":"主人喜欢清淡口味","tags":"饮食"}`)
	var created struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil || created.ID == 0 {
		t.Fatalf("note 返回异常: %s err=%v", out, err)
	}

	var m Memory
	if err := db.First(&m, created.ID).Error; err != nil {
		t.Fatalf("note 未落库: %v", err)
	}
	if m.Source != "self" || m.Status != "active" || m.Type != "偏好" {
		t.Fatalf("note 字段不符: %+v", m)
	}

	future := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	out = runMyTool("note", `{"type":"决定","content":"下周陪主人体检","follow_up_at":"`+future+`"}`)
	var second struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &second); err != nil || second.ID == 0 {
		t.Fatalf("note 带到期时间返回异常: %s", out)
	}

	out = runMyTool("memory_search", `{"query":"口味"}`)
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

	out = runMyTool("memory_search", `{"query":"体检"}`)
	if !strings.Contains(out, "下周陪主人体检") {
		t.Fatalf("memory_search 未命中到期条目: %s", out)
	}

	if out := runMyTool("memory_search", `{"query":"不存在的词"}`); out != "[]" {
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
		if got := extractJSON(in); got != want {
			t.Fatalf("extractJSON(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetMemoryStatusAndClearFollowUps(t *testing.T) {
	setupTestDB(t)
	m := &Memory{Type: "决定", Source: "master", Content: "旧决定", Status: "active"}
	if err := createMemory(m); err != nil {
		t.Fatalf("createMemory: %v", err)
	}
	future := time.Now().Add(time.Hour)
	m2 := &Memory{Type: "事实", Source: "self", Content: "到期的事", Status: "active", FollowUpAt: &future}
	if err := createMemory(m2); err != nil {
		t.Fatalf("createMemory: %v", err)
	}

	newID := uint(99)
	if err := setMemoryStatus(m.ID, "merged", &newID); err != nil {
		t.Fatalf("setMemoryStatus: %v", err)
	}
	var got Memory
	db.First(&got, m.ID)
	if got.Status != "merged" || got.SupersededBy == nil || *got.SupersededBy != newID {
		t.Fatalf("merged 未落对: %+v", got)
	}

	due, err := dueMemories(time.Now().Add(2 * time.Hour))
	if err != nil || len(due) != 1 {
		t.Fatalf("dueMemories 应命中 1 条: %v %v", due, err)
	}
	if err := clearFollowUps([]uint{due[0].ID}); err != nil {
		t.Fatalf("clearFollowUps: %v", err)
	}
	db.First(&got, due[0].ID)
	if got.FollowUpAt != nil {
		t.Fatalf("follow_up_at 未清空: %+v", got)
	}
}

func TestOutboxBudgetCount(t *testing.T) {
	setupTestDB(t)
	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	if err := addOutbox("已发的话", &now); err != nil {
		t.Fatalf("addOutbox: %v", err)
	}
	if err := addOutbox("昨天发的", &yesterday); err != nil {
		t.Fatalf("addOutbox: %v", err)
	}
	if err := addOutbox("还没发的", nil); err != nil {
		t.Fatalf("addOutbox: %v", err)
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if n := countOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour)); n != 1 {
		t.Fatalf("今天已发送应为 1 条,得到 %d", n)
	}
	pending, err := pendingOutbox()
	if err != nil || len(pending) != 1 || pending[0].Content != "还没发的" {
		t.Fatalf("pendingOutbox 应命中未发送的老话: %+v %v", pending, err)
	}
}
