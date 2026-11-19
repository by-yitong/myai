package reflection

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"myai/internal/llm"
	"myai/internal/logx"
	"myai/internal/memory"
	"myai/internal/prompt"
	"myai/internal/store"
)

type reflectNewEntry struct {
	Type       string `json:"type"`
	Source     string `json:"source"`
	Content    string `json:"content"`
	Tags       string `json:"tags"`
	FollowUpAt string `json:"follow_up_at"`
}

type reflectUpdate struct {
	ID           int64  `json:"id"`
	Status       string `json:"status"`
	SupersededBy int64  `json:"superseded_by"`
}

type reflectTodoEntry struct {
	Content string `json:"content"`
	DueAt   string `json:"due_at"`
}

type reflectResult struct {
	New        []reflectNewEntry  `json:"new"`
	Update     []reflectUpdate    `json:"update"`
	Todos      []reflectTodoEntry `json:"todos"`
	CoreRecent string             `json:"core_recent"`
	CoreBusy   string             `json:"core_busy"`
}

type mirrorTrim struct {
	ID     int64  `json:"id"`
	Reason string `json:"reason"`
}

type mirrorResult struct {
	Trim     []mirrorTrim `json:"trim"`
	CoreSelf string       `json:"core_self"`
}

func RunSleep(sessionID string) {
	var b strings.Builder
	b.WriteString("本次会话流水:\n")
	for _, s := range store.SessionTranscript(sessionID) {
		b.WriteString(s.Role + ": " + s.Content + "\n")
	}
	b.WriteString("\n当前 core.md:\n" + memory.ReadCore())

	out, err := llm.CallLLMFn(prompt.SleepPrompt, b.String())
	if err != nil {
		logx.PrintToStderr("睡前复盘调用模型失败: %v", err)
		return
	}

	var result reflectResult
	if err := json.Unmarshal([]byte(ExtractJSON(out)), &result); err != nil {
		path := filepath.Join(memory.Dir(), "reflect-"+time.Now().Format("20060102150405")+".log")
		if writeErr := os.WriteFile(path, []byte(out), 0o644); writeErr != nil {
			logx.PrintToStderr("睡前复盘:失败输出写入 %s 也失败: %v", path, writeErr)
			return
		}
		logx.PrintToStderr("睡前复盘:模型输出不是合法 JSON,原始输出已写入 %s,本次未落库", path)
		return
	}

	newIDs := make([]int64, 0, len(result.New))
	for _, n := range result.New {
		m := &store.Memory{Type: n.Type, Source: n.Source, Content: n.Content, Tags: n.Tags, Status: "active"}
		if n.FollowUpAt != "" {
			if t, err := time.Parse(time.RFC3339, n.FollowUpAt); err == nil {
				m.FollowUpAt = &t
			}
		}
		if err := store.CreateMemory(m); err != nil {
			logx.PrintToStderr("睡前复盘:写入记忆失败: %v", err)
			continue
		}
		newIDs = append(newIDs, int64(m.ID))
	}

	updated := 0
	for _, u := range result.Update {
		if u.ID <= 0 || (u.Status != "merged" && u.Status != "expired") {
			continue
		}
		if err := store.SetMemoryStatus(uint(u.ID), u.Status, ResolveSupersededBy(u.SupersededBy, newIDs)); err != nil {
			logx.PrintToStderr("睡前复盘:更新记忆 %d 失败: %v", u.ID, err)
			continue
		}
		updated++
	}

	for _, td := range result.Todos {
		if td.Content == "" {
			logx.PrintToStderr("睡前复盘:待办缺内容,跳过该条")
			continue
		}
		item := &store.Todo{Content: td.Content, Status: "open"}
		if td.DueAt != "" {
			t, err := time.Parse(time.RFC3339, td.DueAt)
			if err != nil {
				logx.PrintToStderr("睡前复盘:待办 due_at 非法,跳过该条: %q", td.Content)
				continue
			}
			item.DueAt = &t
		}
		if err := store.CreateTodo(item); err != nil {
			logx.PrintToStderr("睡前复盘:写入待办失败: %v", err)
		}
	}

	if result.CoreRecent != "" {
		if err := memory.UpdateSection("最近", result.CoreRecent); err != nil {
			logx.PrintToStderr("睡前复盘:更新 core.md 失败: %v", err)
		}
	}
	if result.CoreBusy != "" {
		if err := memory.UpdateSection("在忙什么", result.CoreBusy); err != nil {
			logx.PrintToStderr("睡前复盘:更新 core.md 失败: %v", err)
		}
	}

	fmt.Printf("睡前复盘:新增 %d 条,更新 %d 条\n", len(newIDs), updated)
}

func ResolveSupersededBy(v int64, newIDs []int64) *uint {
	if v <= 0 || v > int64(len(newIDs)) {
		return nil
	}
	id := uint(newIDs[v-1])
	return &id
}

func RunMirror() {
	items, err := store.ActiveSelfReactions()
	if err != nil {
		logx.PrintToStderr("照镜子:读取自我反应失败: %v", err)
		return
	}

	var b strings.Builder
	b.WriteString("自我反应记忆:\n")
	for _, m := range items {
		b.WriteString(fmt.Sprintf("id=%d content=%s\n", m.ID, m.Content))
	}
	b.WriteString("\n当前#我现在的样子:\n" + memory.ReadSection("我现在的样子"))

	out, err := llm.Call(prompt.MirrorPrompt, b.String())
	if err != nil {
		logx.PrintToStderr("照镜子调用模型失败: %v", err)
		return
	}

	var result mirrorResult
	if err := json.Unmarshal([]byte(ExtractJSON(out)), &result); err != nil {
		path := filepath.Join(memory.Dir(), "mirror-"+time.Now().Format("20060102150405")+".log")
		if writeErr := os.WriteFile(path, []byte(out), 0o644); writeErr != nil {
			logx.PrintToStderr("照镜子:失败输出写入 %s 也失败: %v", path, writeErr)
			return
		}
		logx.PrintToStderr("照镜子:模型输出不是合法 JSON,原始输出已写入 %s,本次未变更", path)
		return
	}

	trimmed := 0
	for _, t := range result.Trim {
		if t.ID <= 0 {
			continue
		}
		if err := store.SetMemoryStatus(uint(t.ID), "expired", nil); err != nil {
			logx.PrintToStderr("照镜子:修剪记忆 %d 失败: %v", t.ID, err)
			continue
		}
		trimmed++
		fmt.Printf("修剪 %d:%s\n", t.ID, t.Reason)
	}

	if result.CoreSelf != "" {
		if err := memory.UpdateSection("我现在的样子", result.CoreSelf); err != nil {
			logx.PrintToStderr("照镜子:更新 core.md 失败: %v", err)
		}
	}
	fmt.Printf("照镜子:修剪了 %d 条自我反应\n", trimmed)
}

func ExtractJSON(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i >= 0 {
			s = s[i+1:]
		}
		if i := strings.LastIndex(s, "```"); i >= 0 {
			s = s[:i]
		}
		s = strings.TrimSpace(s)
	}
	if i := strings.Index(s, "{"); i > 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			s = s[i : j+1]
		}
	}
	return s
}
