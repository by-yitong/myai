package heart

import (
	"fmt"
	"strings"
	"time"

	"myai/internal/channel"
	"myai/internal/llm"
	"myai/internal/logx"
	"myai/internal/memory"
	"myai/internal/prompt"
	"myai/internal/store"
)

func Run() {
	RunWakeInner(false)
}

func RunWakeQuiet() {
	RunWakeInner(true)
}

func WeekdayCN(t time.Time) string {
	names := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return names[int(t.Weekday())]
}

func RunWakeInner(quiet bool) {
	now := time.Now()
	if store.MasterSleeping() {
		logx.PrintToStderr("[主动开口] 主人在睡觉,不打扰")
		return
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	limit := store.SayDailyLimit()
	if sent := store.CountOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour)); sent >= int64(limit) {
		if !quiet {
			fmt.Println("今天已经说得够多了")
		}
		return
	}
	if streak := store.UnreadStreak(); streak >= store.UnreadStreakStop {
		logx.PrintToStderr("[主动开口] 连续 %d 次没回复,先不打扰,等主人说话", streak)
		return
	}

	due, err := store.DueMemories(now)
	if err != nil {
		logx.PrintToStderr("主动开口:查询到期记忆失败: %v", err)
		return
	}
	pending, err := store.PendingOutbox()
	if err != nil {
		logx.PrintToStderr("主动开口:查询想说的话失败: %v", err)
		return
	}
	overdue, err := store.OverdueTodos(now)
	if err != nil {
		logx.PrintToStderr("主动开口:查询逾期待办失败: %v", err)
		return
	}
	if len(due) == 0 && len(pending) == 0 && len(overdue) == 0 {
		if !quiet {
			fmt.Println("今天没有想说的")
		}
		return
	}

	sent := store.CountOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour))
	var b strings.Builder
	b.WriteString("现在的时间:" + now.Format("2006-01-02 15:04 ") + WeekdayCN(now) + "\n")
	b.WriteString("主人当前状态:" + store.MasterStatusText() + "\n")
	b.WriteString(fmt.Sprintf("今天我已主动开口 %d 次 / 上限 %d 次;上次主动开口后主人还没回我 %d 次(连续 %d 次没回复就先闭嘴)\n\n", sent, limit, store.UnreadStreak(), store.UnreadStreakStop))
	b.WriteString("到期的牵挂:\n")
	for _, m := range due {
		b.WriteString(fmt.Sprintf("id=%d type=%s content=%s\n", m.ID, m.Type, m.Content))
	}
	b.WriteString("\n逾期待办:\n")
	for _, td := range overdue {
		b.WriteString(fmt.Sprintf("id=%d content=%s\n", td.ID, td.Content))
	}
	b.WriteString("\n一直没说出口的话:\n")
	for _, o := range pending {
		b.WriteString(o.Content + "\n")
	}
	b.WriteString("\n我的随身记忆 core.md:\n" + memory.ReadCore())

	out, err := llm.CallLLMFn(prompt.WakePrompt, b.String())
	if err != nil {
		logx.PrintToStderr("主动开口调用模型失败: %v", err)
		return
	}

	sentence := strings.TrimSpace(out)
	if sentence == "" {
		logx.PrintToStderr("主动开口:模型没有输出")
		return
	}
	if !isWorthSaying(sentence) {
		logx.PrintToStderr("主动开口:产出疑似寒暄,丢弃不发: %q", sentence)
		return
	}

	saidToMaster := false
	if channel.CanPushMaster() {
		if err := channel.PushMaster(sentence); err != nil {
			logx.PrintToStderr("主动开口:渠道推送失败,本次不标记已发,下次 wake 重试: %v", err)
			if err := store.AddOutbox(sentence, nil); err != nil {
				logx.PrintToStderr("主动开口:写入 outbox 失败: %v", err)
			}
			return
		}
		if !quiet {
			fmt.Println(sentence)
		}
		saidToMaster = true
		store.BumpUnreadStreak()
	} else {
		logx.PrintToStderr("主动开口:没有可推送的渠道,仅打印到终端")
	}

	if err := store.AddOutbox(sentence, &now); err != nil {
		logx.PrintToStderr("主动开口:写入 outbox 失败: %v", err)
		return
	}
	ids := make([]uint, 0, len(due))
	for _, m := range due {
		ids = append(ids, m.ID)
	}
	if err := store.ClearFollowUps(ids); err != nil {
		logx.PrintToStderr("主动开口:清理 follow_up_at 失败: %v", err)
	}
	oldIDs := make([]uint, 0, len(pending))
	for _, o := range pending {
		oldIDs = append(oldIDs, o.ID)
	}
	if err := store.MarkOutboxSent(oldIDs, now); err != nil {
		logx.PrintToStderr("主动开口:标记老话已发失败: %v", err)
	}
	if !saidToMaster && !quiet {
		fmt.Println(sentence)
	}
}
