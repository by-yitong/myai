package main

import (
	"fmt"
	"strings"
	"time"
)

func runWake() {
	runWakeInner(false)
}

func runWakeQuiet() {
	runWakeInner(true)
}

func weekdayCN(t time.Time) string {
	names := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return names[int(t.Weekday())]
}

func runWakeInner(quiet bool) {
	now := time.Now()
	if masterSleeping() {
		printToStderr("[主动开口] 主人在睡觉,不打扰")
		return
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	limit := sayDailyLimit()
	if sent := countOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour)); sent >= int64(limit) {
		if !quiet {
			fmt.Println("今天已经说得够多了")
		}
		return
	}
	if streak := unreadStreak(); streak >= unreadStreakStop {
		printToStderr("[主动开口] 连续 %d 次没回复,先不打扰,等主人说话", streak)
		return
	}

	due, err := dueMemories(now)
	if err != nil {
		printToStderr("主动开口:查询到期记忆失败: %v", err)
		return
	}
	pending, err := pendingOutbox()
	if err != nil {
		printToStderr("主动开口:查询想说的话失败: %v", err)
		return
	}
	overdue, err := overdueTodos(now)
	if err != nil {
		printToStderr("主动开口:查询逾期待办失败: %v", err)
		return
	}
	if len(due) == 0 && len(pending) == 0 && len(overdue) == 0 {
		if !quiet {
			fmt.Println("今天没有想说的")
		}
		return
	}

	sent := countOutboxSentBetween(dayStart, dayStart.Add(24*time.Hour))
	var b strings.Builder
	b.WriteString("现在的时间:" + now.Format("2006-01-02 15:04 ") + weekdayCN(now) + "\n")
	b.WriteString("主人当前状态:" + masterStatusText() + "\n")
	b.WriteString(fmt.Sprintf("今天我已主动开口 %d 次 / 上限 %d 次;上次主动开口后主人还没回我 %d 次(连续 %d 次没回复就先闭嘴)\n\n", sent, limit, unreadStreak(), unreadStreakStop))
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
	b.WriteString("\n我的随身记忆 core.md:\n" + readCore())

	out, err := callLLMFn(wakePrompt, b.String())
	if err != nil {
		printToStderr("主动开口调用模型失败: %v", err)
		return
	}

	sentence := strings.TrimSpace(out)
	if sentence == "" {
		printToStderr("主动开口:模型没有输出")
		return
	}
	if !isWorthSaying(sentence) {
		printToStderr("主动开口:产出疑似寒暄,丢弃不发: %q", sentence)
		return
	}

	mountQQChannel()
	saidToMaster := false
	if hubCanPushMaster() {
		if err := hubPushMaster(sentence); err != nil {
			printToStderr("主动开口:渠道推送失败,本次不标记已发,下次 wake 重试: %v", err)
			if err := addOutbox(sentence, nil); err != nil {
				printToStderr("主动开口:写入 outbox 失败: %v", err)
			}
			return
		}
		if !quiet {
			fmt.Println(sentence)
		}
		saidToMaster = true
		bumpUnreadStreak()
	} else if cfg := loadQQConfig(); cfg.credReady() && cfg.MasterOpenID == "" {
		printToStderr("主动开口:已配置 QQ 凭据但缺 QQ_MASTER_OPENID,不推送,仅打印到终端")
	}

	if err := addOutbox(sentence, &now); err != nil {
		printToStderr("主动开口:写入 outbox 失败: %v", err)
		return
	}
	ids := make([]uint, 0, len(due))
	for _, m := range due {
		ids = append(ids, m.ID)
	}
	if err := clearFollowUps(ids); err != nil {
		printToStderr("主动开口:清理 follow_up_at 失败: %v", err)
	}
	oldIDs := make([]uint, 0, len(pending))
	for _, o := range pending {
		oldIDs = append(oldIDs, o.ID)
	}
	if err := markOutboxSent(oldIDs, now); err != nil {
		printToStderr("主动开口:标记老话已发失败: %v", err)
	}
	if !saidToMaster && !quiet {
		fmt.Println(sentence)
	}
}
