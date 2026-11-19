package heart

import (
	"errors"
	"fmt"
	"io"
	"myai/internal/channel"
	"myai/internal/llm"
	"myai/internal/memory"
	"myai/internal/store"
	"myai/internal/tools"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeQQChannel struct{}

func (f *fakeQQChannel) Name() string            { return "qq" }
func (f *fakeQQChannel) Start() error            { return nil }
func (f *fakeQQChannel) CanPushMaster() bool     { return false }
func (f *fakeQQChannel) PushMaster(string) error { return nil }

var (
	errTestModel = errors.New("model fail")
	errTestPush  = errors.New("push fail")
)

func seedHeartTodo(t *testing.T, td *store.Todo) {
	t.Helper()
	if err := store.CreateTodo(td); err != nil {
		t.Fatalf("seed todo: %v", err)
	}
}

func withWakeSpy(t *testing.T) *int {
	t.Helper()
	calls := 0
	orig := WakeFn
	WakeFn = func() { calls++ }
	t.Cleanup(func() { WakeFn = orig })
	return &calls
}

func seedDueMemory(t *testing.T) {
	t.Helper()
	past := time.Now().Add(-time.Hour)
	if err := store.CreateMemory(&store.Memory{Type: "事实", Source: "master", Content: "主人约了爬山", Status: "active", FollowUpAt: &past}); err != nil {
		t.Fatalf("createMemory: %v", err)
	}
}

func setupHeartDB(t *testing.T) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "heart.db"))
	t.Setenv("MEMORY_DIR", t.TempDir())
	if err := store.Init(); err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	if err := memory.Init(); err != nil {
		t.Fatalf("memory.Init: %v", err)
	}
}

func withHeartbeatWakeSpy(t *testing.T) *int {
	t.Helper()
	calls := 0
	orig := WakeFn
	WakeFn = func() { calls++ }
	t.Cleanup(func() { WakeFn = orig })
	return &calls
}

func fakeHeartbeatLLM(t *testing.T, reply string, err error) {
	t.Helper()
	orig := llm.CallLLMFn
	llm.CallLLMFn = func(_, _ string) (string, error) { return reply, err }
	t.Cleanup(func() { llm.CallLLMFn = orig })
}

func outboxAll(t *testing.T) []store.Outbox {
	t.Helper()
	var list []store.Outbox
	if err := store.DB().Order("id ASC").Find(&list).Error; err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	return list
}

func captureStdoutText(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	fn()
	w.Close()
	os.Stdout = orig
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return string(b)
}

func TestJitteredIntervalStaysWithin20Percent(t *testing.T) {
	base := 15 * time.Minute
	lo := time.Duration(float64(base) * 0.8)
	hi := time.Duration(float64(base) * 1.2)
	seen := map[time.Duration]bool{}
	for i := 0; i < 1000; i++ {
		got := jitteredInterval(base)
		if got < lo || got > hi {
			t.Fatalf("第 %d 次抖动越界: %v 不在 [%v, %v]", i+1, got, lo, hi)
		}
		seen[got] = true
	}
	if len(seen) < 2 {
		t.Fatalf("抖动应产生不同间隔,1000 次只有 %d 种取值", len(seen))
	}
}

func TestSlowBeatEmptyOutputWritesNothingAndSkipsWake(t *testing.T) {
	setupHeartDB(t)
	fakeHeartbeatLLM(t, "   \n\t", nil)
	wake := withHeartbeatWakeSpy(t)

	slowBeatOnce()

	if *wake != 0 {
		t.Fatalf("空输出不应触发 wake,得到 %d 次", *wake)
	}
	if got := outboxAll(t); len(got) != 0 {
		t.Fatalf("空输出不应写 outbox: %+v", got)
	}
}

func TestSlowBeatNonEmptyWritesPendingOutboxAndWakes(t *testing.T) {
	setupHeartDB(t)
	fakeHeartbeatLLM(t, "主人,上次你说的那本书我读完了", nil)
	wake := withHeartbeatWakeSpy(t)

	slowBeatOnce()

	if *wake != 1 {
		t.Fatalf("非空输出应触发一次 wake,得到 %d 次", *wake)
	}
	got := outboxAll(t)
	if len(got) != 1 || got[0].Content != "主人,上次你说的那本书我读完了" || got[0].SentAt != nil {
		t.Fatalf("应写入一条 SentAt=nil 的 outbox: %+v", got)
	}
}

func TestSlowBeatModelErrorSkipsRound(t *testing.T) {
	setupHeartDB(t)
	fakeHeartbeatLLM(t, "", errTestModel)
	wake := withHeartbeatWakeSpy(t)

	slowBeatOnce()

	if *wake != 0 {
		t.Fatalf("模型失败不应触发 wake,得到 %d 次", *wake)
	}
	if got := outboxAll(t); len(got) != 0 {
		t.Fatalf("模型失败不应写 outbox: %+v", got)
	}
}

func TestStartHeartbeatsDisabledWhenNonPositive(t *testing.T) {
	t.Setenv("QQ_HEARTBEAT_MINUTES", "0")
	t.Setenv("QQ_REFLECT_MINUTES", "-5")
	if started := StartBeats(); started != 0 {
		t.Fatalf("两个间隔都 <=0 时不应启动任何心跳,实际启动 %d 个", started)
	}
}

func TestFastBeatNothingDueSkipsWakeAndStaysQuietOnStdout(t *testing.T) {
	setupHeartDB(t)
	wake := withHeartbeatWakeSpy(t)

	out := captureStdoutText(t, fastBeatOnce)

	if strings.TrimSpace(out) != "" {
		t.Fatalf("心跳路径不应向 stdout 打印任何内容: %q", out)
	}
	if *wake != 0 {
		t.Fatalf("无事时不应触发 wake,得到 %d 次", *wake)
	}
}

func TestFastBeatDueMemoryTriggersWake(t *testing.T) {
	setupHeartDB(t)
	seedDueMemory(t)
	wake := withHeartbeatWakeSpy(t)

	fastBeatOnce()

	if *wake != 1 {
		t.Fatalf("有到期牵挂应触发一次 wake,得到 %d 次", *wake)
	}
}

func TestFastBeatBudgetSpentSkipsWake(t *testing.T) {
	setupHeartDB(t)
	now := time.Now()
	for _, content := range []string{"第一句", "第二句"} {
		if err := store.AddOutbox(content, &now); err != nil {
			t.Fatalf("store.AddOutbox: %v", err)
		}
	}
	seedDueMemory(t)
	wake := withHeartbeatWakeSpy(t)

	fastBeatOnce()

	if *wake != 0 {
		t.Fatalf("今日预算用尽时不应再触发 wake,得到 %d 次", *wake)
	}
}

func TestRunWakeQuietKeepsBehaviorWithoutStdout(t *testing.T) {
	setupHeartDB(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")
	t.Setenv("QQ_MASTER_OPENID", "")
	seedDueMemory(t)
	fakeHeartbeatLLM(t, "该去爬山了", nil)

	out := captureStdoutText(t, RunWakeQuiet)

	if strings.TrimSpace(out) != "" {
		t.Fatalf("静默 wake 不应向 stdout 打印任何内容: %q", out)
	}
	list := outboxAll(t)
	if len(list) != 1 || list[0].SentAt == nil {
		t.Fatalf("静默 wake 应照旧落库并置已发: %+v", list)
	}
}

func TestFastBeatDefersWhenMasterTalking(t *testing.T) {
	setupHeartDB(t)
	if err := store.AddOutbox("欠着的一句老话", nil); err != nil {
		t.Fatalf("addOutbox: %v", err)
	}

	origWake := WakeFn
	called := false
	WakeFn = func() { called = true }
	defer func() { WakeFn = origWake }()

	origBusy := MasterBusyFn
	defer func() { MasterBusyFn = origBusy }()

	MasterBusyFn = func(time.Time) bool { return true }
	fastBeatOnce()
	if called {
		t.Fatalf("主人在忙,快心跳不应开口")
	}

	MasterBusyFn = func(time.Time) bool { return false }
	fastBeatOnce()
	if !called {
		t.Fatalf("主人空闲,快心跳应开口")
	}
}

func TestIsWorthSayingFiltersChitchat(t *testing.T) {
	bad := []string{
		"在吗", "在吗?", "嗨", "你好呀", "早上好", "晚安啦",
		"最近怎么样", "好久不见!", "  在忙吗  ", "hi",
	}
	for _, s := range bad {
		if isWorthSaying(s) {
			t.Fatalf("%q 应被判为寒暄丢弃", s)
		}
	}
	good := []string{
		"你昨天说今天要答辩,现在怎么样了?",
		"还书这件事逾期三天了,别忘了",
		"我复盘时发现自己最近比喻用太多,你觉得烦吗",
		"早上好,今天是你说的发布会日子,别忘了看",
	}
	for _, s := range good {
		if !isWorthSaying(s) {
			t.Fatalf("%q 是有具体事的话,不应被过滤", s)
		}
	}
}

func TestFastBeatOverdueTodoTriggersWakeUntilDone(t *testing.T) {
	setupHeartDB(t)
	past := time.Now().Add(-time.Hour)
	td := &store.Todo{Content: "给妈妈回电话", Status: "open", DueAt: &past}
	seedHeartTodo(t, td)
	wake := withWakeSpy(t)

	fastBeatOnce()

	if *wake != 1 {
		t.Fatalf("逾期待办应触发一次 wake,得到 %d 次", *wake)
	}

	if got := tools.Run("todo_done", fmt.Sprintf(`{"id":%d,"note":"打完了"}`, td.ID)); !strings.Contains(got, `"status":"done"`) {
		t.Fatalf("todo_done 失败: %s", got)
	}
	fastBeatOnce()
	if *wake != 1 {
		t.Fatalf("待办收掉后不应再触发 wake,得到 %d 次", *wake)
	}
}

func TestWakeInputIncludesOverdueTodosAndKeepsThemOpen(t *testing.T) {
	setupHeartDB(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")
	t.Setenv("QQ_MASTER_OPENID", "")
	past := time.Now().Add(-time.Hour)
	seedHeartTodo(t, &store.Todo{Content: "给妈妈回电话", Status: "open", DueAt: &past})

	var gotInput string
	origLLM := llm.CallLLMFn
	llm.CallLLMFn = func(_, input string) (string, error) {
		gotInput = input
		return "该给妈妈回电话了", nil
	}
	defer func() { llm.CallLLMFn = origLLM }()

	channel.Register(&fakeQQChannel{})

	RunWakeQuiet()

	if !strings.Contains(gotInput, "逾期待办") || !strings.Contains(gotInput, "给妈妈回电话") {
		t.Fatalf("wake 输入应包含逾期待办段: %q", gotInput)
	}
	var td store.Todo
	if err := store.DB().First(&td).Error; err != nil {
		t.Fatalf("查待办: %v", err)
	}
	if td.Status != "open" || td.DueAt == nil {
		t.Fatalf("开口后不应改动 todos(持续硌着由预算兜底): %+v", td)
	}
}

func TestSlowBeatInputIncludesDatedTodos(t *testing.T) {
	setupHeartDB(t)
	future := time.Now().Add(24 * time.Hour)
	seedHeartTodo(t, &store.Todo{Content: "下周陪主人体检", Status: "open", DueAt: &future})

	var gotInput string
	origLLM := llm.CallLLMFn
	llm.CallLLMFn = func(_, input string) (string, error) {
		gotInput = input
		return "", nil
	}
	defer func() { llm.CallLLMFn = origLLM }()

	slowBeatOnce()

	if !strings.Contains(gotInput, "带期限的待办") || !strings.Contains(gotInput, "下周陪主人体检") {
		t.Fatalf("念头复盘输入应包含带期限的待办: %q", gotInput)
	}
}
