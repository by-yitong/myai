package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func withHeartbeatWakeSpy(t *testing.T) *int {
	t.Helper()
	calls := 0
	orig := heartbeatWakeFn
	heartbeatWakeFn = func() { calls++ }
	t.Cleanup(func() { heartbeatWakeFn = orig })
	return &calls
}

func fakeHeartbeatLLM(t *testing.T, reply string, err error) {
	t.Helper()
	orig := callLLMFn
	callLLMFn = func(_, _ string) (string, error) { return reply, err }
	t.Cleanup(func() { callLLMFn = orig })
}

func outboxAll(t *testing.T) []Outbox {
	t.Helper()
	var list []Outbox
	if err := db.Order("id ASC").Find(&list).Error; err != nil {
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
	setupQQStore(t)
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
	setupQQStore(t)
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
	setupQQStore(t)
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
	if started := startHeartbeats(); started != 0 {
		t.Fatalf("两个间隔都 <=0 时不应启动任何心跳,实际启动 %d 个", started)
	}
}

func TestFastBeatNothingDueSkipsWakeAndStaysQuietOnStdout(t *testing.T) {
	setupQQStore(t)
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
	setupQQStore(t)
	seedDueMemory(t)
	wake := withHeartbeatWakeSpy(t)

	fastBeatOnce()

	if *wake != 1 {
		t.Fatalf("有到期牵挂应触发一次 wake,得到 %d 次", *wake)
	}
}

func TestFastBeatBudgetSpentSkipsWake(t *testing.T) {
	setupQQStore(t)
	now := time.Now()
	for _, content := range []string{"第一句", "第二句"} {
		if err := addOutbox(content, &now); err != nil {
			t.Fatalf("addOutbox: %v", err)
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
	setupQQStore(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")
	t.Setenv("QQ_MASTER_OPENID", "")
	seedDueMemory(t)
	fakeHeartbeatLLM(t, "该去爬山了", nil)

	out := captureStdoutText(t, runWakeQuiet)

	if strings.TrimSpace(out) != "" {
		t.Fatalf("静默 wake 不应向 stdout 打印任何内容: %q", out)
	}
	list := outboxAll(t)
	if len(list) != 1 || list[0].SentAt == nil {
		t.Fatalf("静默 wake 应照旧落库并置已发: %+v", list)
	}
}

func TestFastBeatDefersWhenMasterTalking(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origWake := heartbeatWakeFn
	called := false
	heartbeatWakeFn = func() { called = true }
	defer func() { heartbeatWakeFn = origWake }()

	if err := addOutbox("欠着的一句老话", nil); err != nil {
		t.Fatalf("addOutbox: %v", err)
	}
	now := time.Now()
	p := qq.peer("master-openid")
	qq.touchPeer(p, now.Add(-2*time.Minute))
	fastBeatOnce()
	if called {
		t.Fatalf("主人 2 分钟前还在说话,快心跳不应开口")
	}

	qq.touchPeer(p, now.Add(-11*time.Minute))
	fastBeatOnce()
	if !called {
		t.Fatalf("主人已 11 分钟没说话,快心跳应开口")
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
