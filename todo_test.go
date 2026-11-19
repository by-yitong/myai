package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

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

func seedTodo(t *testing.T, td *Todo) {
	t.Helper()
	if err := db.Create(td).Error; err != nil {
		t.Fatalf("seed todo: %v", err)
	}
}

func todoListIDs(t *testing.T, argsJSON string) []uint {
	t.Helper()
	out := runMyTool("todo_list", argsJSON)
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
	if got := runMyTool("todo_add", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}
	if got := runMyTool("todo_add", `{"due_at":"2026-11-19T09:00:00+08:00"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 content 应返回错误: %s", got)
	}
	if got := runMyTool("todo_add", `{"content":"买酱油","due_at":"明天上午"}`); got != `{"error":"invalid due_at"}` {
		t.Fatalf("坏 due_at 应返回错误: %s", got)
	}

	id := decodeToolID(t, runMyTool("todo_add", `{"content":"买酱油"}`))
	var td Todo
	if err := db.First(&td, id).Error; err != nil {
		t.Fatalf("todo 未落库: %v", err)
	}
	if td.Status != "open" || td.DueAt != nil || td.DoneAt != nil || td.Note != "" {
		t.Fatalf("新待办应为 open 且无任何时间: %+v", td)
	}

	due := "2026-11-20T18:00:00+08:00"
	dueID := decodeToolID(t, runMyTool("todo_add", `{"content":"周五还书","due_at":"`+due+`"}`))
	var withDue Todo
	if err := db.First(&withDue, dueID).Error; err != nil {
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
	seedTodo(t, &Todo{Content: "无期", Status: "open"})
	seedTodo(t, &Todo{Content: "早", Status: "open", DueAt: &dueEarly})
	seedTodo(t, &Todo{Content: "晚", Status: "open", DueAt: &dueLate})
	seedTodo(t, &Todo{Content: "同早", Status: "open", DueAt: &dueEarly})
	seedTodo(t, &Todo{Content: "先完成", Status: "done", DoneAt: &doneEarly})
	seedTodo(t, &Todo{Content: "后完成", Status: "done", DoneAt: &doneLate})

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

	out := runMyTool("todo_list", `{bad json`)
	if out != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", out)
	}
}

func TestTodoListCapsAtTwenty(t *testing.T) {
	setupTestDB(t)
	for i := 0; i < 25; i++ {
		seedTodo(t, &Todo{Content: fmt.Sprintf("待办%d", i), Status: "open"})
	}
	if got := len(todoListIDs(t, `{}`)); got != 20 {
		t.Fatalf("todo_list 应限 20 条,得到 %d", got)
	}
}

func TestTodoDoneAllBranches(t *testing.T) {
	setupTestDB(t)
	if got := runMyTool("todo_done", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}
	if got := runMyTool("todo_done", `{"note":"x"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 id 应返回错误: %s", got)
	}
	if got := runMyTool("todo_done", `{"id":999}`); got != `{"error":"todo not found"}` {
		t.Fatalf("不存在的待办应返回错误: %s", got)
	}

	id := decodeToolID(t, runMyTool("todo_add", `{"content":"还书"}`))
	out := runMyTool("todo_done", fmt.Sprintf(`{"id":%d,"note":"主人说书已经还了"}`, id))
	if want := fmt.Sprintf(`{"id":%d,"status":"done"}`, id); out != want {
		t.Fatalf("todo_done 返回不符: %s 想 %s", out, want)
	}
	var td Todo
	if err := db.First(&td, id).Error; err != nil {
		t.Fatalf("查待办失败: %v", err)
	}
	if td.Status != "done" || td.DoneAt == nil || td.Note != "主人说书已经还了" {
		t.Fatalf("done 未落对: %+v", td)
	}

	if got := runMyTool("todo_done", fmt.Sprintf(`{"id":%d}`, id)); got != `{"error":"todo not found"}` {
		t.Fatalf("已终态再 done 应返回错误: %s", got)
	}

	dropped := &Todo{Content: "放弃的", Status: "dropped"}
	seedTodo(t, dropped)
	if got := runMyTool("todo_done", fmt.Sprintf(`{"id":%d}`, dropped.ID)); got != `{"error":"todo not found"}` {
		t.Fatalf("dropped 也算终态: %s", got)
	}
}

func TestReflectCreatesTodosSkipsInvalidDueAt(t *testing.T) {
	setupQQStore(t)
	reply := `{"new":[],"update":[],"todos":[{"content":"周五前还书","due_at":"2026-11-20T18:00:00+08:00"},{"content":"修键盘","due_at":"not-a-time"},{"content":"给猫买粮","due_at":""}],"core_recent":"","core_busy":""}`
	fakeHeartbeatLLM(t, reply, nil)

	runSleep("no-such-session")

	var list []Todo
	if err := db.Order("id ASC").Find(&list).Error; err != nil {
		t.Fatalf("查 todos: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("应落库 2 条待办(非法 due_at 跳过),得到 %d: %+v", len(list), list)
	}
	if list[0].Content != "周五前还书" || list[0].Status != "open" || list[0].DueAt == nil {
		t.Fatalf("带时间的待办未落对: %+v", list[0])
	}
	if list[1].Content != "给猫买粮" || list[1].Status != "open" || list[1].DueAt != nil {
		t.Fatalf("无时间的待办未落对: %+v", list[1])
	}
	for _, td := range list {
		if strings.Contains(td.Content, "修键盘") {
			t.Fatalf("非法 due_at 的待办应被跳过: %+v", td)
		}
	}
}

func TestFastBeatOverdueTodoTriggersWakeUntilDone(t *testing.T) {
	setupQQStore(t)
	past := time.Now().Add(-time.Hour)
	td := &Todo{Content: "给妈妈回电话", Status: "open", DueAt: &past}
	seedTodo(t, td)
	wake := withHeartbeatWakeSpy(t)

	fastBeatOnce()

	if *wake != 1 {
		t.Fatalf("逾期待办应触发一次 wake,得到 %d 次", *wake)
	}

	if got := runMyTool("todo_done", fmt.Sprintf(`{"id":%d,"note":"打完了"}`, td.ID)); !strings.Contains(got, `"status":"done"`) {
		t.Fatalf("todo_done 失败: %s", got)
	}
	fastBeatOnce()
	if *wake != 1 {
		t.Fatalf("待办收掉后不应再触发 wake,得到 %d 次", *wake)
	}
}

func TestWakeInputIncludesOverdueTodosAndKeepsThemOpen(t *testing.T) {
	setupQQStore(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")
	t.Setenv("QQ_MASTER_OPENID", "")
	past := time.Now().Add(-time.Hour)
	seedTodo(t, &Todo{Content: "给妈妈回电话", Status: "open", DueAt: &past})

	var gotInput string
	origLLM := callLLMFn
	callLLMFn = func(_, input string) (string, error) {
		gotInput = input
		return "该给妈妈回电话了", nil
	}
	defer func() { callLLMFn = origLLM }()

	h := swapHub(t)
	h.register(&fakeChannel{chName: "qq", pushable: false})

	runWakeQuiet()

	if !strings.Contains(gotInput, "逾期待办") || !strings.Contains(gotInput, "给妈妈回电话") {
		t.Fatalf("wake 输入应包含逾期待办段: %q", gotInput)
	}
	var td Todo
	if err := db.First(&td).Error; err != nil {
		t.Fatalf("查待办: %v", err)
	}
	if td.Status != "open" || td.DueAt == nil {
		t.Fatalf("开口后不应改动 todos(持续硌着由预算兜底): %+v", td)
	}
}

func TestSlowBeatInputIncludesDatedTodos(t *testing.T) {
	setupQQStore(t)
	future := time.Now().Add(24 * time.Hour)
	seedTodo(t, &Todo{Content: "下周陪主人体检", Status: "open", DueAt: &future})

	var gotInput string
	origLLM := callLLMFn
	callLLMFn = func(_, input string) (string, error) {
		gotInput = input
		return "", nil
	}
	defer func() { callLLMFn = origLLM }()

	slowBeatOnce()

	if !strings.Contains(gotInput, "带期限的待办") || !strings.Contains(gotInput, "下周陪主人体检") {
		t.Fatalf("念头复盘输入应包含带期限的待办: %q", gotInput)
	}
}
