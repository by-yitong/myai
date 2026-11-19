package tools

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"myai/internal/memory"
	"myai/internal/store"
)

func setupToolsDB(t *testing.T) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "tools.db"))
	t.Setenv("MEMORY_DIR", t.TempDir())
	if err := store.Init(); err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	if err := memory.Init(); err != nil {
		t.Fatalf("memory.Init: %v", err)
	}
}

func decodeToolID(t *testing.T, out string) uint {
	t.Helper()
	var got struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.ID == 0 {
		t.Fatalf("应返回非零 id: %s err=%v", out, err)
	}
	return got.ID
}

func parseRFC3339(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("解析时间 %q: %v", s, err)
	}
	return at
}

func seedTodo(t *testing.T, td *store.Todo) {
	t.Helper()
	if err := store.DB().Create(td).Error; err != nil {
		t.Fatalf("seed todo: %v", err)
	}
}

func todoListIDs(t *testing.T, argsJSON string) []uint {
	t.Helper()
	out := Run("todo_list", argsJSON)
	var items []struct {
		ID      uint       `json:"id"`
		Content string     `json:"content"`
		Status  string     `json:"status"`
		DueAt   *time.Time `json:"due_at"`
	}
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("todo_list 返回非 JSON 数组: %s err=%v", out, err)
	}
	ids := make([]uint, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestTodoAddAllBranches(t *testing.T) {
	setupTestDB(t)
	if got := Run("todo_add", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}
	if got := Run("todo_add", `{"due_at":"2026-11-19T09:00:00+08:00"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 content 应返回错误: %s", got)
	}
	if got := Run("todo_add", `{"content":"买酱油","due_at":"明天上午"}`); got != `{"error":"invalid due_at"}` {
		t.Fatalf("坏 due_at 应返回错误: %s", got)
	}

	id := decodeToolID(t, Run("todo_add", `{"content":"买酱油"}`))
	var td store.Todo
	if err := store.DB().First(&td, id).Error; err != nil {
		t.Fatalf("todo 未落库: %v", err)
	}
	if td.Status != "open" || td.DueAt != nil || td.DoneAt != nil || td.Note != "" {
		t.Fatalf("新待办应为 open 且无任何时间: %+v", td)
	}

	due := "2026-11-20T18:00:00+08:00"
	dueID := decodeToolID(t, Run("todo_add", `{"content":"周五还书","due_at":"`+due+`"}`))
	var withDue store.Todo
	if err := store.DB().First(&withDue, dueID).Error; err != nil {
		t.Fatalf("todo 未落库: %v", err)
	}
	if withDue.DueAt == nil || !withDue.DueAt.Equal(parseRFC3339(t, due)) {
		t.Fatalf("due_at 未落对: %+v", withDue)
	}
}

func TestTodoListOrderingIncludeDoneAndLimit(t *testing.T) {
	setupTestDB(t)
	dueEarly := time.Date(2026, 11, 1, 9, 0, 0, 0, time.Local)
	dueLate := time.Date(2026, 11, 2, 9, 0, 0, 0, time.Local)
	doneEarly := time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	doneLate := time.Date(2026, 11, 11, 9, 0, 0, 0, time.Local)
	seedTodo(t, &store.Todo{Content: "无期", Status: "open"})
	seedTodo(t, &store.Todo{Content: "早", Status: "open", DueAt: &dueEarly})
	seedTodo(t, &store.Todo{Content: "晚", Status: "open", DueAt: &dueLate})
	seedTodo(t, &store.Todo{Content: "同早", Status: "open", DueAt: &dueEarly})
	seedTodo(t, &store.Todo{Content: "先完成", Status: "done", DoneAt: &doneEarly})
	seedTodo(t, &store.Todo{Content: "后完成", Status: "done", DoneAt: &doneLate})

	got := todoListIDs(t, `{}`)
	want := []uint{2, 4, 3, 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("默认列表应为 due_at 升序 NULL 最后再按 id,得到 %v 想 %v", got, want)
	}

	got = todoListIDs(t, `{"include_done":true}`)
	want = []uint{2, 4, 3, 1, 6, 5}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("include_done 应把终态按 DoneAt 倒序排后,得到 %v 想 %v", got, want)
	}

	out := Run("todo_list", `{bad json`)
	if out != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", out)
	}
}

func TestTodoListCapsAtTwenty(t *testing.T) {
	setupTestDB(t)
	for i := 0; i < 25; i++ {
		seedTodo(t, &store.Todo{Content: fmt.Sprintf("待办%d", i), Status: "open"})
	}
	if got := len(todoListIDs(t, `{}`)); got != 20 {
		t.Fatalf("todo_list 应限 20 条,得到 %d", got)
	}
}

func TestTodoDoneAllBranches(t *testing.T) {
	setupTestDB(t)
	if got := Run("todo_done", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}
	if got := Run("todo_done", `{"note":"x"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 id 应返回错误: %s", got)
	}
	if got := Run("todo_done", `{"id":999}`); got != `{"error":"todo not found"}` {
		t.Fatalf("不存在的待办应返回错误: %s", got)
	}

	id := decodeToolID(t, Run("todo_add", `{"content":"还书"}`))
	out := Run("todo_done", fmt.Sprintf(`{"id":%d,"note":"主人说书已经还了"}`, id))
	if want := fmt.Sprintf(`{"id":%d,"status":"done"}`, id); out != want {
		t.Fatalf("todo_done 返回不符: %s 想 %s", out, want)
	}
	var td store.Todo
	if err := store.DB().First(&td, id).Error; err != nil {
		t.Fatalf("查待办失败: %v", err)
	}
	if td.Status != "done" || td.DoneAt == nil || td.Note != "主人说书已经还了" {
		t.Fatalf("done 未落对: %+v", td)
	}

	if got := Run("todo_done", fmt.Sprintf(`{"id":%d}`, id)); got != `{"error":"todo not found"}` {
		t.Fatalf("已终态再 done 应返回错误: %s", got)
	}

	dropped := &store.Todo{Content: "放弃的", Status: "dropped"}
	seedTodo(t, dropped)
	if got := Run("todo_done", fmt.Sprintf(`{"id":%d}`, dropped.ID)); got != `{"error":"todo not found"}` {
		t.Fatalf("dropped 也算终态: %s", got)
	}
}
