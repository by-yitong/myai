package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func seedSchedule(t *testing.T, s *Schedule) {
	t.Helper()
	if err := db.Create(s).Error; err != nil {
		t.Fatalf("seed schedule: %v", err)
	}
}

func TestSchedAddAllBranches(t *testing.T) {
	setupTestDB(t)
	if got := runMyTool("sched_add", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}
	if got := runMyTool("sched_add", `{"at":"2026-11-19T09:00:00+08:00"}`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("缺 content 应返回错误: %s", got)
	}
	if got := runMyTool("sched_add", `{"content":"喝水","at":"九点"}`); got != `{"error":"invalid at"}` {
		t.Fatalf("坏 at 应返回错误: %s", got)
	}
	if got := runMyTool("sched_add", `{"content":"喝水","at":"2026-11-19T09:00:00+08:00","repeat":"weekly"}`); got != `{"error":"invalid repeat"}` {
		t.Fatalf("坏 repeat 应返回错误: %s", got)
	}

	atStr := time.Now().Add(time.Hour).Format(time.RFC3339)
	out := runMyTool("sched_add", `{"content":"喝水","at":"`+atStr+`"}`)
	var once struct {
		ID        uint      `json:"id"`
		NextRunAt time.Time `json:"next_run_at"`
	}
	if err := json.Unmarshal([]byte(out), &once); err != nil || once.ID == 0 {
		t.Fatalf("once 返回异常: %s err=%v", out, err)
	}
	if !once.NextRunAt.Equal(parseRFC3339(t, atStr)) {
		t.Fatalf("once 的 next_run_at 应等于 at: %s", out)
	}
	var s Schedule
	if err := db.First(&s, once.ID).Error; err != nil {
		t.Fatalf("sched 未落库: %v", err)
	}
	if s.Repeat != "" || s.Status != "active" || s.LastRunAt != nil {
		t.Fatalf("once 初始状态不符: %+v", s)
	}

	pastStr := time.Now().Add(-25 * time.Hour).Format(time.RFC3339)
	out = runMyTool("sched_add", `{"content":"早安","at":"`+pastStr+`","repeat":"daily"}`)
	if err := json.Unmarshal([]byte(out), &once); err != nil || once.ID == 0 {
		t.Fatalf("daily 返回异常: %s err=%v", out, err)
	}
	past := parseRFC3339(t, pastStr)
	if !once.NextRunAt.Equal(past.Add(48 * time.Hour)) {
		t.Fatalf("daily 已过的 at 应顺延到未来最近同钟点(+48h): %s", out)
	}
	var daily Schedule
	if err := db.First(&daily, once.ID).Error; err != nil {
		t.Fatalf("sched 未落库: %v", err)
	}
	if daily.Repeat != "daily" || daily.Status != "active" {
		t.Fatalf("daily 初始状态不符: %+v", daily)
	}
}

func TestSchedListOrderingAndFields(t *testing.T) {
	setupTestDB(t)
	if got := runMyTool("sched_list", `{}`); got != "[]" {
		t.Fatalf("空列表应返回 []: %s", got)
	}
	if got := runMyTool("sched_list", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}

	nextLate := time.Date(2026, 11, 20, 9, 0, 0, 0, time.Local)
	nextEarly := time.Date(2026, 11, 19, 9, 0, 0, 0, time.Local)
	nextOld := time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)
	lastRun := time.Date(2026, 11, 18, 9, 0, 5, 0, time.Local)
	seedSchedule(t, &Schedule{Content: "晚的", Repeat: "daily", NextRunAt: nextLate, Status: "active"})
	seedSchedule(t, &Schedule{Content: "早的", Repeat: "daily", NextRunAt: nextEarly, Status: "active"})
	seedSchedule(t, &Schedule{Content: "已完成的", Repeat: "", NextRunAt: nextOld, LastRunAt: &lastRun, Status: "done"})

	out := runMyTool("sched_list", `{}`)
	var items []schedItem
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("sched_list 返回非 JSON 数组: %s err=%v", out, err)
	}
	if len(items) != 3 {
		t.Fatalf("应返回 3 条: %s", out)
	}
	if items[0].Content != "早的" || items[1].Content != "晚的" || items[2].Content != "已完成的" {
		t.Fatalf("active 按时间在前,done 排最后: %s", out)
	}
	if items[0].LastRunAt != nil || items[2].LastRunAt == nil || items[2].Status != "done" {
		t.Fatalf("字段不符: %s", out)
	}
}

func TestSchedDelAllBranches(t *testing.T) {
	setupTestDB(t)
	if got := runMyTool("sched_del", `{"id":999}`); got != `{"error":"sched not found"}` {
		t.Fatalf("不存在的任务应返回错误: %s", got)
	}
	if got := runMyTool("sched_del", `{bad json`); got != `{"error":"invalid arguments"}` {
		t.Fatalf("坏 JSON 应返回错误: %s", got)
	}
	id := decodeToolID(t, runMyTool("sched_add", `{"content":"喝水","at":"2026-11-19T09:00:00+08:00"}`))
	if got := runMyTool("sched_del", fmt.Sprintf(`{"id":%d}`, id)); got != fmt.Sprintf(`{"id":%d}`, id) {
		t.Fatalf("删除返回不符: %s", got)
	}
	var n int64
	if err := db.Model(&Schedule{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("删除后应物理清空: n=%d err=%v", n, err)
	}
	if got := runMyTool("sched_del", fmt.Sprintf(`{"id":%d}`, id)); got != `{"error":"sched not found"}` {
		t.Fatalf("重复删除应返回错误: %s", got)
	}
}

func TestScheduleDailyDuePushesAndRollsNextDay(t *testing.T) {
	setupQQStore(t)
	fakeHeartbeatLLM(t, "主人早,新的一天", nil)
	h := swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true}
	h.register(qqch)
	due := time.Now().Add(-time.Hour)
	s := &Schedule{Content: "早安问候", Repeat: "daily", NextRunAt: due, Status: "active"}
	seedSchedule(t, s)

	out := captureStderrText(t, fastBeatOnce)

	if !strings.Contains(out, "[心跳] 定时任务:执行 1 个,成功 1") {
		t.Fatalf("应有定时任务汇总日志: %q", out)
	}
	if len(qqch.pushed) != 1 || qqch.pushed[0] != "主人早,新的一天" {
		t.Fatalf("应经渠道推送一句: %+v", qqch.pushed)
	}
	var got Schedule
	if err := db.First(&got, s.ID).Error; err != nil {
		t.Fatalf("查 schedule: %v", err)
	}
	if got.Status != "active" || got.LastRunAt == nil {
		t.Fatalf("daily 成功后应记 LastRunAt 且保持 active: %+v", got)
	}
	if roll := got.NextRunAt.Sub(due); roll < 24*time.Hour || roll > 25*time.Hour {
		t.Fatalf("daily 成功后 NextRunAt 应滚动 +24h,实际滚动 %v: %+v", roll, got)
	}
	if !got.NextRunAt.After(time.Now()) {
		t.Fatalf("daily 滚动后应指向未来: %+v", got)
	}
}

func TestScheduleOnceDuePushesAndMarksDone(t *testing.T) {
	setupQQStore(t)
	fakeHeartbeatLLM(t, "主人,该喝水了", nil)
	h := swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true}
	h.register(qqch)
	due := time.Now().Add(-time.Minute)
	s := &Schedule{Content: "喝水提醒", Repeat: "", NextRunAt: due, Status: "active"}
	seedSchedule(t, s)

	fastBeatOnce()

	if len(qqch.pushed) != 1 || qqch.pushed[0] != "主人,该喝水了" {
		t.Fatalf("once 到点应推送一句: %+v", qqch.pushed)
	}
	var got Schedule
	if err := db.First(&got, s.ID).Error; err != nil {
		t.Fatalf("查 schedule: %v", err)
	}
	if got.Status != "done" || got.LastRunAt == nil {
		t.Fatalf("once 成功后应置 done 并记 LastRunAt: %+v", got)
	}
	if !got.NextRunAt.Equal(due) {
		t.Fatalf("once 不应改动 NextRunAt: %+v", got)
	}
}

func TestSchedulePushFailureKeepsRetry(t *testing.T) {
	setupQQStore(t)
	fakeHeartbeatLLM(t, "主人,该喝水了", nil)
	h := swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true, pushErr: errTestPush}
	h.register(qqch)
	due := time.Now().Add(-time.Minute)
	s := &Schedule{Content: "喝水提醒", Repeat: "", NextRunAt: due, Status: "active"}
	seedSchedule(t, s)

	out := captureStderrText(t, fastBeatOnce)

	if !strings.Contains(out, "成功 0") || !strings.Contains(out, "推送失败") {
		t.Fatalf("推送失败应记 stderr 且成功数为 0: %q", out)
	}
	var got Schedule
	if err := db.First(&got, s.ID).Error; err != nil {
		t.Fatalf("查 schedule: %v", err)
	}
	if got.Status != "active" || got.LastRunAt != nil || !got.NextRunAt.Equal(due) {
		t.Fatalf("推送失败不应推进任务: %+v", got)
	}
}

func TestScheduleModelErrorKeepsRetry(t *testing.T) {
	setupQQStore(t)
	fakeHeartbeatLLM(t, "", errTestModel)
	h := swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true}
	h.register(qqch)
	due := time.Now().Add(-time.Minute)
	s := &Schedule{Content: "喝水提醒", Repeat: "", NextRunAt: due, Status: "active"}
	seedSchedule(t, s)

	fastBeatOnce()

	if len(qqch.pushed) != 0 {
		t.Fatalf("模型失败不应推送: %+v", qqch.pushed)
	}
	var got Schedule
	if err := db.First(&got, s.ID).Error; err != nil {
		t.Fatalf("查 schedule: %v", err)
	}
	if got.Status != "active" || got.LastRunAt != nil || !got.NextRunAt.Equal(due) {
		t.Fatalf("模型失败不应推进任务: %+v", got)
	}
}

func TestScheduleDeferredWhileMasterTalking(t *testing.T) {
	setupQQStore(t)
	fakeHeartbeatLLM(t, "主人,该喝水了", nil)
	h := swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true}
	h.register(qqch)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()
	qq.touchPeer(qq.peer("master-openid"), time.Now().Add(-2*time.Minute))
	due := time.Now().Add(-time.Minute)
	s := &Schedule{Content: "喝水提醒", Repeat: "", NextRunAt: due, Status: "active"}
	seedSchedule(t, s)

	out := captureStderrText(t, fastBeatOnce)

	if !strings.Contains(out, "定时任务推迟到下一跳") {
		t.Fatalf("主人聊天中应推迟定时任务: %q", out)
	}
	if len(qqch.pushed) != 0 {
		t.Fatalf("推迟时不应推送: %+v", qqch.pushed)
	}
	var got Schedule
	if err := db.First(&got, s.ID).Error; err != nil {
		t.Fatalf("查 schedule: %v", err)
	}
	if got.Status != "active" || got.LastRunAt != nil || !got.NextRunAt.Equal(due) {
		t.Fatalf("推迟时不应推进 NextRunAt: %+v", got)
	}
}

func TestScheduleFutureNotDueDoesNothing(t *testing.T) {
	setupQQStore(t)
	fakeHeartbeatLLM(t, "x", nil)
	h := swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true}
	h.register(qqch)
	seedSchedule(t, &Schedule{Content: "未来的事", Repeat: "", NextRunAt: time.Now().Add(time.Hour), Status: "active"})

	out := captureStderrText(t, fastBeatOnce)

	if strings.Contains(out, "定时任务") {
		t.Fatalf("未到点不应触发定时任务日志: %q", out)
	}
	if !strings.Contains(out, "[心跳] 无事") {
		t.Fatalf("未到点应照常进入原有心跳逻辑: %q", out)
	}
	if len(qqch.pushed) != 0 {
		t.Fatalf("未到点不应推送: %+v", qqch.pushed)
	}
}
