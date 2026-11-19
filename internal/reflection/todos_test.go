package reflection

import (
	"path/filepath"
	"strings"
	"testing"

	"myai/internal/llm"
	"myai/internal/memory"
	"myai/internal/store"
)

func setupReflDB(t *testing.T) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "refl.db"))
	t.Setenv("MEMORY_DIR", t.TempDir())
	if err := store.Init(); err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	if err := memory.Init(); err != nil {
		t.Fatalf("memory.Init: %v", err)
	}
}

func TestReflectCreatesTodosSkipsInvalidDueAt(t *testing.T) {
	setupReflDB(t)
	reply := `{"new":[],"update":[],"todos":[{"content":"周五前还书","due_at":"2026-11-20T18:00:00+08:00"},{"content":"修键盘","due_at":"not-a-time"},{"content":"给猫买粮","due_at":""}],"core_recent":"","core_busy":""}`
	orig := llm.CallLLMFn
	llm.CallLLMFn = func(_, _ string) (string, error) { return reply, nil }
	t.Cleanup(func() { llm.CallLLMFn = orig })

	RunSleep("no-such-session")

	var list []store.Todo
	if err := store.DB().Order("id ASC").Find(&list).Error; err != nil {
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
