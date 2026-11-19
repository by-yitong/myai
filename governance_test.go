package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/by-yitong/botgo/dto"
)

func TestRefContent(t *testing.T) {
	if got := qqRefContent([]byte(`{"msg_elements":[{"content":"原话A"}]}`)); got != "原话A" {
		t.Fatalf("直接形态应取到引用: %q", got)
	}
	wrapped := []byte(`{"op":0,"t":"GROUP_AT_MESSAGE_CREATE","d":{"msg_elements":[{"content":"原话B"}]}}`)
	if got := qqRefContent(wrapped); got != "原话B" {
		t.Fatalf("剥 d 形态应取到引用: %q", got)
	}
	if got := qqRefContent([]byte(`{"content":"无引用"}`)); got != "" {
		t.Fatalf("无 msg_elements 应为空: %q", got)
	}
	if got := qqRefContent(nil); got != "" {
		t.Fatalf("空输入应为空: %q", got)
	}
}

func TestGroupHandlerAppendsQuote(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()

	raw := []byte(`{"id":"m-q1","group_id":"gq","content":"<@bot-1> 什么意思","author":{"id":"master-openid","member_nickname":"老板"},"mentions":[{"id":"bot-1","bot":true}],"msg_elements":[{"content":"好嘞,有事随时喊我～<@589E3520>","message_type":103}]}`)
	pl := &dto.WSPayload{WSPayloadBase: dto.WSPayloadBase{Type: "GROUP_AT_MESSAGE_CREATE"}, RawMessage: raw}
	var data dto.WSGroupATMessageData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := qqGroupHandler()(pl, &data); err != nil {
		t.Fatalf("handler: %v", err)
	}
	select {
	case p := <-calls:
		if !strings.Contains(p[1], "[引用] 好嘞,有事随时喊我～<@589E3520>") {
			t.Fatalf("模型输入应附带引用原话: %q", p[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("应触发自动回复判断")
	}
	mergeWindowElapsed(t)
}

func TestAutoReplyIncludesOwnRecentReplies(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()
	logSessionGroup("grp-gx", "gx", "assistant", "我刚说过这句话")

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()

	qqGroupSetActive("gx")
	qqDispatchGroup(groupMsg("m-1", "gx", "随便说说", "u-aaaa1111", "", "alice"), true)
	select {
	case p := <-calls:
		if !strings.Contains(p[1], "你最近已经说过的话") || !strings.Contains(p[1], "我刚说过这句话") {
			t.Fatalf("上下文应附带自己最近的回复: %q", p[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("应触发自动回复判断")
	}
	mergeWindowElapsed(t)
}

func TestCleanFaceTags(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"原生表情转文字", `<faceType=4,faceId="",ext="eyJ0ZXh0IjoiW+i/h+i9vV0ifQ=="> 你好`, "[过载] 你好"},
		{"无法解析就删除", `<faceType=4,faceId="">` + "在吗", "在吗"},
		{"坏 base64 删除", `<faceType=4,ext="!!!">` + "嗯", "嗯"},
		{"无标签不动", "普通消息", "普通消息"},
	}
	for _, c := range cases {
		if got := qqCleanFaceTags(c.in); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestSplitQQMessages(t *testing.T) {
	got := splitQQMessages("第一条\n第二条\n\n  第三条  \n")
	if len(got) != 3 || got[0] != "第一条" || got[2] != "第三条" {
		t.Fatalf("应按行拆成 3 条: %v", got)
	}
	if out := splitQQMessages("  \n\n  "); len(out) != 0 {
		t.Fatalf("纯空白应得 0 条: %v", out)
	}
	many := make([]string, 0, 10)
	for i := 0; i < 10; i++ {
		many = append(many, "第几条")
	}
	merged := splitQQMessages(strings.Join(many, "\n"))
	if len(merged) != 1 || !strings.Contains(merged[0], "\n") {
		t.Fatalf("超过上限应合并成一条保底: %v", merged)
	}
}

func TestFinishTurnSplitsMessages(t *testing.T) {
	setupQQStore(t)
	var got []string
	qqFinishTurn(func(content string) error { got = append(got, content); return nil }, nil, "s1", "第一条\n第二条\n\n第三条", nil)
	if len(got) != 3 || got[0] != "第一条" || got[1] != "第二条" || got[2] != "第三条" {
		t.Fatalf("应逐条发送: %v", got)
	}
	var rows int64
	db.Model(&Session{}).Where("session_id = ? AND role = ?", "s1", "assistant").Count(&rows)
	if rows != 3 {
		t.Fatalf("每条应独立落库, got %d", rows)
	}
}

func TestGovernanceTools(t *testing.T) {
	setupQQStore(t)
	if out := runMyTool("master_status", `{"status":"睡觉","note":"23点说的"}`); !strings.Contains(out, "睡觉") {
		t.Fatalf("设置状态失败: %s", out)
	}
	if !masterSleeping() {
		t.Fatal("应为睡觉状态")
	}
	if got := getSetting(settingStatusNote, ""); got != "23点说的" {
		t.Fatalf("note 应落库: %q", got)
	}
	if out := runMyTool("master_status", `{"status":"空闲"}`); !strings.Contains(out, `""`) {
		t.Fatalf("清除状态失败: %s", out)
	}
	if masterSleeping() {
		t.Fatal("空闲后不应是睡觉状态")
	}
	if out := runMyTool("master_status", `{"status":"喝茶"}`); !strings.Contains(out, "error") {
		t.Fatalf("非法状态应报错: %s", out)
	}
	if out := runMyTool("say_limit", `{"limit":5}`); !strings.Contains(out, `"limit":5`) {
		t.Fatalf("调整上限失败: %s", out)
	}
	if sayDailyLimit() != 5 {
		t.Fatalf("上限应为 5, got %d", sayDailyLimit())
	}
	if out := runMyTool("say_limit", `{}`); !strings.Contains(out, `"limit":5`) {
		t.Fatalf("查看上限失败: %s", out)
	}
	if out := runMyTool("say_limit", `{"limit":99}`); !strings.Contains(out, "error") {
		t.Fatalf("超范围应报错: %s", out)
	}
	if sayDailyLimit() != 5 {
		t.Fatalf("失败的调整不应生效, got %d", sayDailyLimit())
	}
}

func TestWakeGovernanceGates(t *testing.T) {
	setupQQStore(t)
	if err := addOutbox("有句想说的话", nil); err != nil {
		t.Fatalf("addOutbox: %v", err)
	}
	orig := callLLMFn
	called := false
	callLLMFn = func(_, _ string) (string, error) {
		called = true
		return "", nil
	}
	defer func() { callLLMFn = orig }()

	_ = setSetting(settingMasterStatus, "睡觉")
	runWakeInner(true)
	if called {
		t.Fatal("主人在睡觉不应开口")
	}

	clearMasterStatus()
	_ = setSetting(settingUnreadStreak, "2")
	called = false
	runWakeInner(true)
	if called {
		t.Fatal("连续 2 次没回复不应开口")
	}

	_ = setSetting(settingUnreadStreak, "1")
	_ = setSetting(settingSayLimit, "0")
	called = false
	runWakeInner(true)
	if called {
		t.Fatal("上限为 0 不应开口")
	}

	_ = setSetting(settingSayLimit, "3")
	called = false
	runWakeInner(true)
	if !called {
		t.Fatal("正常情况下有事应该说")
	}
}

func TestHandleC2CResetsStreakAndSleep(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()
	_ = setSetting(settingUnreadStreak, "2")
	_ = setSetting(settingMasterStatus, "睡觉")
	_ = setSetting(settingStatusNote, "昨晚说的")

	origModel := qqModelTurn
	qqModelTurn = fakeModelTurn("早呀", nil, nil)
	defer func() { qqModelTurn = origModel }()
	origSend := qqSendC2C
	qqSendC2C = func(string, string, string) error { return nil }
	defer func() { qqSendC2C = origSend }()

	qqHandleC2C("master-openid", "m-1", "我醒了")
	if unreadStreak() != 0 {
		t.Fatalf("主人来消息应清零未回复计数, got %d", unreadStreak())
	}
	if masterSleeping() {
		t.Fatal("主人来消息应清除睡觉状态")
	}
}

func TestSendSplitGroup(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	var sends []string
	origSend := qqSendGroup
	qqSendGroup = func(_, _, content string) error {
		sends = append(sends, content)
		return nil
	}
	defer func() { qqSendGroup = origSend }()

	if err := qqSendSplitGroup("g9", "m-1", "grp-g9", "第一句\n第二句"); err != nil {
		t.Fatalf("拆条发送失败: %v", err)
	}
	if len(sends) != 2 || sends[0] != "第一句" || sends[1] != "第二句" {
		t.Fatalf("应逐条发两条: %v", sends)
	}
	var rows int64
	db.Model(&Session{}).Where("session_id = ? AND group_id = ? AND role = ?", "grp-g9", "g9", "assistant").Count(&rows)
	if rows != 2 {
		t.Fatalf("每条应独立落库, got %d", rows)
	}
}
