package heart

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"myai/internal/channel"
	"myai/internal/llm"
	"myai/internal/logx"
	"myai/internal/memory"
	"myai/internal/prompt"
	"myai/internal/store"
)

const (
	heartbeatFastEnv     = "HEARTBEAT_MINUTES"
	heartbeatSlowEnv     = "REFLECT_MINUTES"
	heartbeatFastLegacy  = "QQ_HEARTBEAT_MINUTES"
	heartbeatSlowLegacy  = "QQ_REFLECT_MINUTES"
	heartbeatFastDefault = 15
	heartbeatSlowDefault = 180
	heartbeatRecentLimit = 20
	heartbeatTodoLimit   = 10
	heartbeatTalkGuard   = 10 * time.Minute
)

var MasterBusyFn func(now time.Time) bool

func masterBusy(now time.Time) bool {
	return MasterBusyFn != nil && MasterBusyFn(now)
}

var qqChitchatPrefixes = []string{
	"在吗", "在忙", "睡了吗", "睡了么", "起了吗", "吃了吗", "忙吗",
	"最近怎么样", "最近好吗", "最近咋样", "好久不见", "好想聊天",
	"早上好", "中午好", "下午好", "晚上好", "早安", "晚安", "午安",
	"你好", "哈喽", "嗨", "hello", "hi", "在？", "在?",
}

func isWorthSaying(sentence string) bool {
	s := strings.TrimSpace(strings.Trim(sentence, "!！。.~～?？,， "))
	if len([]rune(s)) < 4 {
		return false
	}
	lowered := strings.ToLower(s)
	for _, p := range qqChitchatPrefixes {
		if strings.HasPrefix(lowered, p) && len([]rune(s)) <= 12 {
			return false
		}
	}
	return true
}

var WakeFn = RunWakeQuiet

func heartbeatMinutes(envKey, legacyKey string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(envKey))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(legacyKey))
	}
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		logx.PrintToStderr("[心跳] %s=%q 不是合法分钟数,按默认 %d 分钟处理", envKey, raw, fallback)
		return fallback
	}
	return v
}

func jitteredInterval(base time.Duration) time.Duration {
	return time.Duration(float64(base) * (0.8 + 0.4*rand.Float64()))
}

func StartBeats() int {
	started := 0
	if fast := heartbeatMinutes(heartbeatFastEnv, heartbeatFastLegacy, heartbeatFastDefault); fast > 0 {
		go heartbeatLoop(time.Duration(fast)*time.Minute, fastBeatOnce)
		logx.PrintToStderr("[心跳] 快心跳已启动:每 %d 分钟左右醒一次,找主动开口的机会", fast)
		started++
	}
	if slow := heartbeatMinutes(heartbeatSlowEnv, heartbeatSlowLegacy, heartbeatSlowDefault); slow > 0 {
		go heartbeatLoop(time.Duration(slow)*time.Minute, slowBeatOnce)
		logx.PrintToStderr("[心跳] 慢心跳已启动:每 %d 分钟左右做一次念头复盘", slow)
		started++
	}
	return started
}

func heartbeatLoop(base time.Duration, action func()) {
	for {
		time.Sleep(jitteredInterval(base))
		heartbeatSafeRun(action)
	}
}

func heartbeatSafeRun(action func()) {
	defer func() {
		if r := recover(); r != nil {
			logx.PrintToStderr("[心跳] 本轮动作 panic,已跳过: %v", r)
		}
	}()
	action()
}

func runDueSchedules() {
	now := time.Now()
	due, err := store.DueSchedules(now)
	if err != nil {
		logx.PrintToStderr("[心跳] 查到期定时任务失败: %v", err)
		return
	}
	if len(due) == 0 {
		return
	}
	if masterBusy(now) {
		logx.PrintToStderr("[心跳] 主人正在聊天,定时任务推迟到下一跳")
		return
	}
	ok := 0
	for _, s := range due {
		if runScheduleTask(s, now) {
			ok++
		}
	}
	logx.PrintToStderr("[心跳] 定时任务:执行 %d 个,成功 %d", len(due), ok)
}

func runScheduleTask(s store.Schedule, now time.Time) bool {
	input := "任务内容:\n" + s.Content + "\n\n我的随身记忆 core.md:\n" + memory.ReadCore()
	out, err := llm.CallLLMFn(prompt.SchedulePrompt, input)
	if err != nil {
		logx.PrintToStderr("[心跳] 定时任务 %d 生成内容失败,下一跳重试: %v", s.ID, err)
		return false
	}
	sentence := strings.TrimSpace(out)
	if sentence == "" {
		logx.PrintToStderr("[心跳] 定时任务 %d 模型没有输出,下一跳重试", s.ID)
		return false
	}
	if err := channel.PushMaster(sentence); err != nil {
		logx.PrintToStderr("[心跳] 定时任务 %d 推送失败,下一跳重试: %v", s.ID, err)
		return false
	}
	if err := store.AdvanceSchedule(&s, now); err != nil {
		logx.PrintToStderr("[心跳] 定时任务 %d 已推送但推进失败: %v", s.ID, err)
		return false
	}
	return true
}

func fastBeatOnce() {
	runDueSchedules()
	now := time.Now()
	due, err := store.DueMemories(now)
	if err != nil {
		logx.PrintToStderr("[心跳] 查到期牵挂失败: %v", err)
		return
	}
	pending, err := store.PendingOutbox()
	if err != nil {
		logx.PrintToStderr("[心跳] 查未发老话失败: %v", err)
		return
	}
	overdue, err := store.OverdueTodos(now)
	if err != nil {
		logx.PrintToStderr("[心跳] 查逾期待办失败: %v", err)
		return
	}
	if len(due) == 0 && len(pending) == 0 && len(overdue) == 0 {
		logx.PrintToStderr("[心跳] 无事")
		return
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if store.CountOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour)) >= int64(store.SayDailyLimit()) {
		logx.PrintToStderr("[心跳] 今天已经说得够多了")
		return
	}
	if store.UnreadStreak() >= store.UnreadStreakStop {
		logx.PrintToStderr("[心跳] 连续 %d 次没回复,这跳不开口", store.UnreadStreak())
		return
	}
	if masterBusy(now) {
		logx.PrintToStderr("[心跳] 主人正在聊天,这跳先不打扰")
		return
	}
	logx.PrintToStderr("[心跳] 有到期的牵挂,尝试开口")
	WakeFn()
}

func slowBeatOnce() {
	recent, err := store.RecentActiveMemories(heartbeatRecentLimit)
	if err != nil {
		logx.PrintToStderr("[心跳] 念头复盘读记忆失败: %v", err)
		return
	}
	pending, err := store.PendingOutbox()
	if err != nil {
		logx.PrintToStderr("[心跳] 念头复盘读未发老话失败: %v", err)
		return
	}
	todos, err := store.DatedTodos(heartbeatTodoLimit)
	if err != nil {
		logx.PrintToStderr("[心跳] 念头复盘读待办失败: %v", err)
		return
	}
	var b strings.Builder
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	b.WriteString("现在的时间:" + now.Format("2006-01-02 15:04 ") + WeekdayCN(now) + "\n")
	b.WriteString("主人当前状态:" + store.MasterStatusText() + "\n")
	b.WriteString(fmt.Sprintf("今天我已主动开口 %d 次 / 上限 %d 次;连续 %d 次没回复\n\n", store.CountOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour)), store.SayDailyLimit(), store.UnreadStreak()))
	b.WriteString("我的随身记忆 core.md:\n" + memory.ReadCore() + "\n\n最近的记忆:\n")
	for _, m := range recent {
		b.WriteString(fmt.Sprintf("id=%d type=%s content=%s\n", m.ID, m.Type, m.Content))
	}
	b.WriteString("\n一直没说出口的话:\n")
	for _, o := range pending {
		b.WriteString(o.Content + "\n")
	}
	b.WriteString("\n带期限的待办:\n")
	for _, td := range todos {
		b.WriteString(fmt.Sprintf("id=%d content=%s\n", td.ID, td.Content))
	}
	out, err := llm.CallLLMFn(prompt.HeartbeatPrompt, b.String())
	if err != nil {
		logx.PrintToStderr("[心跳] 念头复盘调用模型失败,本轮跳过: %v", err)
		return
	}
	sentence := strings.TrimSpace(out)
	if sentence == "" {
		logx.PrintToStderr("[心跳] 想过了,没什么想说的")
		return
	}
	if !isWorthSaying(sentence) {
		logx.PrintToStderr("[心跳] 念头复盘产出疑似寒暄,丢弃不发: %q", sentence)
		return
	}
	if err := store.AddOutbox(sentence, nil); err != nil {
		logx.PrintToStderr("[心跳] 念头复盘写入想说的话失败: %v", err)
		return
	}
	logx.PrintToStderr("[心跳] 有了想说的话,尝试开口")
	if masterBusy(time.Now()) {
		logx.PrintToStderr("[心跳] 主人正在聊天,这跳先不打扰,想说的话留在队列里")
		return
	}
	WakeFn()
}
