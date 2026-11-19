package qq

import (
	"fmt"
	"myai/internal/prompt"
	"myai/internal/store"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/by-yitong/botgo/dto"
)

func resetQQGroups(t *testing.T) {
	t.Helper()
	qqGroupsMu.Lock()
	qqGroups = map[string]*qqGroupSession{}
	qqGroupsMu.Unlock()
}

func shrinkMergeWindow(t *testing.T) {
	t.Helper()
	orig := qqGroupMergeWindow
	qqGroupMergeWindow = 60 * time.Millisecond
	t.Cleanup(func() { qqGroupMergeWindow = orig })
}

func mergeWindowElapsed(t *testing.T) {
	t.Helper()
	time.Sleep(qqGroupMergeWindow + 150*time.Millisecond)
}

func qqGroupLastHit(groupID string) time.Time {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroups[groupID]
	if s == nil {
		return time.Time{}
	}
	return s.lastHit
}

func groupMsg(id, groupID, content, openid, nick, username string) *dto.WSGroupATMessageData {
	return &dto.WSGroupATMessageData{
		ID:      id,
		GroupID: groupID,
		Content: content,
		Author:  &dto.User{ID: openid, MemberNickname: nick, Username: username},
	}
}

func stubAutoLLM(t *testing.T, reply string, err error) chan [2]string {
	t.Helper()
	calls := make(chan [2]string, 8)
	qqGroupLLMFn = func(instructions, input string) (string, error) {
		calls <- [2]string{instructions, input}
		return reply, err
	}
	return calls
}

func stubGroupSend(t *testing.T) chan qqSendRecord {
	t.Helper()
	sends := make(chan qqSendRecord, 8)
	qqSendGroup = func(groupID, msgID, content string) error {
		sends <- qqSendRecord{to: groupID, msgID: msgID, content: content}
		return nil
	}
	return sends
}

func waitForSend(t *testing.T, sends chan qqSendRecord) qqSendRecord {
	t.Helper()
	select {
	case rec := <-sends:
		return rec
	case <-time.After(2 * time.Second):
		t.Fatal("等待群发送超时")
		return qqSendRecord{}
	}
}

func assertNoSend(t *testing.T, sends chan qqSendRecord) {
	t.Helper()
	select {
	case rec := <-sends:
		t.Fatalf("不应发送群消息: %+v", rec)
	case <-time.After(150 * time.Millisecond):
	}
}

func assertNoCall(t *testing.T, calls chan [2]string) {
	t.Helper()
	select {
	case input := <-calls:
		t.Fatalf("不应调用模型: %v", input)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestGroupDispatchAtActivatesThenMerges(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "msg-a1",
		GroupID:  "g1",
		Content:  "<@bot-1> 在吗",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)

	if !qqGroupIsActive("g1") {
		t.Fatal("@ 消息应立即置群 active")
	}
	buf := qqGroupBufSnapshot("g1")
	if len(buf) != 1 || buf[0] != "[老板(主人)(master-o)] 在吗" {
		t.Fatalf("@ 消息应入缓冲且带主人标记: %v", buf)
	}
	select {
	case input := <-calls:
		t.Fatalf("@ 消息不应立即调模型,应等合并窗口: %v", input)
	case <-time.After(20 * time.Millisecond):
	}
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("合并窗口到点应触发一次判断调用")
	}
	assertNoSend(t, sends)

	qqDispatchGroup(groupMsg("msg-c1", "g-cold", "日常灌水", "u1", "", "userA"), true)
	if qqGroupIsActive("g-cold") {
		t.Fatal("非 @ 不应置群 active")
	}
	cold := qqGroupBufSnapshot("g-cold")
	if len(cold) != 1 || cold[0] != "[userA(u1)] 日常灌水" {
		t.Fatalf("非 active 群消息仍应入缓冲: %v", cold)
	}
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
}

func TestGroupEmptyAtMergedAsPlaceholder(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "msg-ea1",
		GroupID:  "ge",
		Content:  "<@bot-1>",
		Author:   &dto.User{ID: "u1"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)

	if buf := qqGroupBufSnapshot("ge"); len(buf) != 1 || buf[0] != "[u1(u1)] [只@了你,没说话]" {
		t.Fatalf("空 @ 应以占位文本入缓冲: %v", buf)
	}
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("空 @ 应进合并窗口并触发判断")
	}
	assertNoSend(t, sends)
}

func TestGroupMergeBurstsIntoSingleReply(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "都在呢,说吧", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "m-1",
		GroupID:  "gm",
		Content:  "<@bot-1> 在吗",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)
	qqDispatchGroup(groupMsg("m-2", "gm", "今天吃啥好", "u-aaaa1111", "", "alice"), true)
	qqDispatchGroup(groupMsg("m-3", "gm", "火锅怎么样", "u-bbbb2222", "", "bob"), true)

	rec := waitForSend(t, sends)
	if rec.to != "gm" || rec.msgID != "m-3" || rec.content != "都在呢,说吧" {
		t.Fatalf("合并后应只回一条且引用最后一条消息: %+v", rec)
	}
	input := <-calls
	if !strings.HasPrefix(input[0], prompt.GroupAutoPrompt) {
		t.Fatalf("合并路径应基于 prompt.GroupAutoPrompt: %q", input[0])
	}
	if !strings.Contains(input[0], "老板(主人)(master-o)") || !strings.Contains(input[0], "bob(u-bbbb22)") {
		t.Fatalf("提示词应锚定新消息发言人: %q", input[0])
	}
	lines := strings.Split(input[1], "\n")
	if len(lines) != 3 ||
		lines[0] != "[老板(主人)(master-o)] 在吗" ||
		lines[1] != "[alice(u-aaaa11)] 今天吃啥好" ||
		lines[2] != "[bob(u-bbbb22)] 火锅怎么样" {
		t.Fatalf("模型输入应为全量缓冲快照: %q", input[1])
	}
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
	assertNoSend(t, sends)
	if !qqGroupIsActive("gm") {
		t.Fatal("合并回复后应续期保持 active")
	}
}

func TestGroupMergeWindowBatches(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "b-1",
		GroupID:  "gb",
		Content:  "<@bot-1> 开聊",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)
	time.Sleep(20 * time.Millisecond)
	qqDispatchGroup(groupMsg("b-2", "gb", "第二条", "u-cccc1111", "", "carol"), true)
	time.Sleep(qqGroupMergeWindow + 100*time.Millisecond)

	input := <-calls
	lines := strings.Split(input[1], "\n")
	if len(lines) != 2 || lines[0] != "[老板(主人)(master-o)] 开聊" || lines[1] != "[carol(u-cccc11)] 第二条" {
		t.Fatalf("窗口内连发应合并进同批: %q", input[1])
	}
	assertNoCall(t, calls)
	assertNoSend(t, sends)

	qqDispatchGroup(groupMsg("b-3", "gb", "窗口后的新消息", "u-dddd2222", "", "dave"), true)
	select {
	case input2 := <-calls:
		lines2 := strings.Split(input2[1], "\n")
		if len(lines2) != 3 || lines2[2] != "[dave(u-dddd22)] 窗口后的新消息" {
			t.Fatalf("窗口过后新消息应另起一批: %q", input2[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("窗口过后新消息应触发新一批判断")
	}
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
}

func TestGroupSenderNames(t *testing.T) {
	text := "[老板(主人)(master-o)] 在吗\n[ovo(abcd1234)] [图片:一只猫]\n没有标签的行"
	got := strings.Join(qqGroupSenderNames(text), ",")
	want := "老板(主人)(master-o),ovo(abcd1234)"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if names := qqGroupSenderNames("纯文本,无标签"); len(names) != 0 {
		t.Fatalf("无标签行不应解析出发言人: %v", names)
	}
}

func TestFixGroupMentions(t *testing.T) {
	resetQQGroups(t)
	const full = "ABCDEFGH12345678ABCDEFGH12345678"
	qqGroupAppendBuf("gf", "m-1", full, "[阿强(ABCDEFGH)] 你好")
	cases := []struct{ name, in, want string }{
		{"8 位补全转新格式", "<@ABCDEFGH> 你说得对", `<qqbot-at-user id="` + full + `" /> 你说得对`},
		{"未知前缀删除", "<@ZZZZZZZZ> 在吗", "在吗"},
		{"完整 openid 转新格式", "<@" + full + "> 来了", `<qqbot-at-user id="` + full + `" /> 来了`},
		{"无标签不动", "早上好", "早上好"},
		{"混合补全与删除", "<@ABCDEFGH> 叫上 <@ZZZZZZZZ> 一起", `<qqbot-at-user id="` + full + `" /> 叫上  一起`},
	}
	for _, c := range cases {
		if got := fixGroupMentions(c.in, "gf"); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	if got := fixGroupMentions("<@ABCDEFGH> 没记录", "g-none"); got != "没记录" {
		t.Fatalf("无成员记录时残缺标签应删除: %q", got)
	}
}

func TestGroupMessageFor(t *testing.T) {
	resetQQGroups(t)
	plain := qqGroupMessageFor("m-1", "普通消息")
	if plain.MsgType != dto.MarkdownMsg || plain.Markdown == nil || plain.Markdown.Content != "普通消息" {
		t.Fatalf("群消息应统一走 markdown: %+v", plain)
	}
	multi := qqGroupMessageFor("m-2", "一\n二\n\n  三  ")
	if multi.Markdown.Content != "一\n\n二\n\n三" {
		t.Fatalf("换行应规整为段落分隔: %q", multi.Markdown.Content)
	}
	if got := qqStripAtTags(`<qqbot-at-user id="ABC" /> 你好`); got != "你好" {
		t.Fatalf("回退文本应剥掉 @ 标签: %q", got)
	}
}

func TestGroupMergeTextReplyRenews(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	qqGroupAppendBuf("g2", "", "u-alice12345", "[alice(u-alice1)] 今天天气真好")
	qqGroupSetActive("g2")
	before := qqGroupLastHit("g2")

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "是呀,适合出门", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(groupMsg("msg-r1", "g2", "有人想出去走走吗", "u-bob1234567", "", "bob"), true)

	select {
	case p := <-calls:
		if !strings.HasPrefix(p[0], prompt.GroupAutoPrompt) {
			t.Fatalf("自动参与应基于 prompt.GroupAutoPrompt: %q", p[0])
		}
		if !strings.Contains(p[0], "alice(u-alice1)") || !strings.Contains(p[0], "bob(u-bob123)") {
			t.Fatalf("提示词应锚定新消息发言人: %q", p[0])
		}
		lines := strings.Split(p[1], "\n")
		if len(lines) != 2 || lines[0] != "[alice(u-alice1)] 今天天气真好" || lines[1] != "[bob(u-bob123)] 有人想出去走走吗" {
			t.Fatalf("模型输入应为缓冲快照且最后一批为新消息: %q", p[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("active 群非 @ 消息应触发合并判断")
	}
	rec := waitForSend(t, sends)
	if rec.to != "g2" || rec.msgID != "msg-r1" || rec.content != "是呀,适合出门" {
		t.Fatalf("自动参与回复参数不对: %+v", rec)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !qqGroupLastHit("g2").After(before) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !qqGroupLastHit("g2").After(before) {
		t.Fatal("自动回复后应续期(lastHit 前移)")
	}
	if !qqGroupIsActive("g2") {
		t.Fatal("续期后应保持 active")
	}
}

func TestGroupMergeEmptyStaysSilent(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	qqGroupAppendBuf("g3", "", "u-alice12345", "[alice(u-alice1)] 随口一句")
	qqGroupSetActive("g3")
	before := qqGroupLastHit("g3")

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "   \n  ", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(groupMsg("msg-e1", "g3", "纯水话", "u-bob1234567", "", "bob"), true)
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("active 群非 @ 消息应触发合并判断调用")
	}
	assertNoSend(t, sends)
	if qqGroupLastHit("g3") != before {
		t.Fatal("空输出不应续期")
	}
	if !qqGroupIsActive("g3") {
		t.Fatal("空输出应保持 active 等 TTL 自然到期")
	}
}

func TestGroupMergeRetireGoesIdle(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	qqGroupSetActive("g4")

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "好,那我先撤了\n[退下]", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(groupMsg("msg-t1", "g4", "你别说话了", "u-bob1234567", "", "bob"), true)
	rec := waitForSend(t, sends)
	if rec.to != "g4" || rec.msgID != "msg-t1" || rec.content != "好,那我先撤了" {
		t.Fatalf("退下应发告别语并剥离标记: %+v", rec)
	}
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("退下前应触发一次合并判断")
	}
	deadline := time.Now().Add(2 * time.Second)
	for qqGroupIsActive("g4") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if qqGroupIsActive("g4") {
		t.Fatal("退下后应置 idle")
	}

	qqDispatchGroup(groupMsg("msg-t2", "g4", "还在吗", "u-bob1234567", "", "bob"), true)
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
}

func TestGroupMergeRetireMarkOnlyStaysSilent(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	qqGroupSetActive("g5")

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "  [退下]  ", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(groupMsg("msg-t3", "g5", "闭嘴", "u-bob1234567", "", "bob"), true)
	<-calls
	assertNoSend(t, sends)
	deadline := time.Now().Add(2 * time.Second)
	for qqGroupIsActive("g5") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if qqGroupIsActive("g5") {
		t.Fatal("裸 [退下] 也应置 idle")
	}
}

func TestGroupMergeModelFailKeepsState(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	qqGroupSetActive("g6")

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", errTestModel)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(groupMsg("msg-f2", "g6", "在聊什么", "u-bob1234567", "", "bob"), true)
	<-calls
	mergeWindowElapsed(t)
	assertNoSend(t, sends)
	if !qqGroupIsActive("g6") {
		t.Fatal("模型失败不应改动状态")
	}
}

func TestGroupSessionTTLExpire(t *testing.T) {
	resetQQGroups(t)
	qqGroupSetActive("g-ttl")
	if !qqGroupIsActive("g-ttl") {
		t.Fatal("setActive 后应 active")
	}
	qqGroupExpire("g-ttl")
	if qqGroupIsActive("g-ttl") {
		t.Fatal("TTL 到点应回 idle")
	}
	qqGroupExpire("g-ttl")
	qqGroupExpire("g-unknown")
	qqGroupIdle("g-ttl")
	qqGroupIdle("g-unknown")
	if qqGroupIsActive("g-ttl") || qqGroupIsActive("g-unknown") {
		t.Fatal("重复 idle/未知群应安全无副作用")
	}
}

func TestGroupBufRollingLimit(t *testing.T) {
	resetQQGroups(t)
	for i := 0; i < 13; i++ {
		qqGroupAppendBuf("g-buf", "id-"+strconv.Itoa(i), "openid"+fmt.Sprintf("%02d", i)+"99", "line-"+strconv.Itoa(i))
	}
	buf := qqGroupBufSnapshot("g-buf")
	if len(buf) != 12 {
		t.Fatalf("缓冲应只留 12 条, got %d", len(buf))
	}
	if buf[0] != "line-1" || buf[11] != "line-12" {
		t.Fatalf("应删掉最旧的 line-0: first=%q last=%q", buf[0], buf[11])
	}
	qqGroupsMu.Lock()
	s := qqGroups["g-buf"]
	msgIDs := append([]string(nil), s.bufMsgIDs...)
	prefix := s.knownOpenIDs["openid01"]
	qqGroupsMu.Unlock()
	if len(msgIDs) != 12 || msgIDs[0] != "id-1" || msgIDs[11] != "id-12" {
		t.Fatalf("bufMsgIDs 应与 buf 一一对应滚动: %v", msgIDs)
	}
	if prefix != "openid0199" {
		t.Fatalf("knownOpenIDs 应记前缀到完整 openid 映射: %q", prefix)
	}
	if snap := qqGroupBufSnapshot("g-missing"); snap != nil {
		t.Fatalf("未知群快照应为空: %v", snap)
	}
}

func TestGroupSpeakerLabelChain(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()

	cases := []struct {
		name           string
		openid, nick   string
		username, want string
	}{
		{"member nickname 优先", "u-nick12345", "小明", "xiao", "[小明(u-nick12)] 嗨"},
		{"回退 username", "u-name12345", "", "xiaoMing", "[xiaoMing(u-name12)] 嗨"},
		{"回退 openid 前 8 位", "abcdef1234567890", "", "", "[abcdef12(abcdef12)] 嗨"},
		{"master 加主人标记", "master-openid", "老板", "", "[老板(主人)(master-o)] 嗨"},
	}
	for _, c := range cases {
		qqDispatchGroup(groupMsg("msg-"+c.openid, "g-label", "嗨", c.openid, c.nick, c.username), true)
	}
	buf := qqGroupBufSnapshot("g-label")
	if len(buf) != len(cases) {
		t.Fatalf("应逐条入缓冲: %v", buf)
	}
	for i, c := range cases {
		if buf[i] != c.want {
			t.Fatalf("%s: got %q want %q", c.name, buf[i], c.want)
		}
	}
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
}

func TestGroupMergePersistsBurstTranscript(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "都在呢,说吧", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "m-p1",
		GroupID:  "persist01",
		Content:  "<@bot-1> 在吗",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)
	qqDispatchGroup(groupMsg("m-p2", "persist01", "今天吃啥好", "u-aaaa1111", "", "alice"), true)

	if rec := waitForSend(t, sends); rec.content != "都在呢,说吧" {
		t.Fatalf("合并后应正常回复: %+v", rec)
	}
	<-calls

	var rows []store.Session
	if err := store.DB().Where("group_id = ?", "persist01").Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("应有 2 条 user + 1 条 assistant, got %d: %+v", len(rows), rows)
	}
	want := []string{"[老板(主人)(master-o)] 在吗", "[alice(u-aaaa11)] 今天吃啥好"}
	for i, line := range want {
		r := rows[i]
		if r.Role != "user" || r.Content != line || r.GroupID != "persist01" || !strings.HasPrefix(r.SessionID, "grp-persist0") {
			t.Fatalf("user 记录 %d 应带标签原文且 group_id 非空: %+v", i, r)
		}
	}
	last := rows[2]
	if last.Role != "assistant" || last.Content != "都在呢,说吧" || last.GroupID != "persist01" || !strings.HasPrefix(last.SessionID, "grp-persist0") {
		t.Fatalf("assistant 记录不对: %+v", last)
	}
	if rows[0].SessionID != rows[2].SessionID {
		t.Fatalf("同一突发应共用 sessionID: %q vs %q", rows[0].SessionID, rows[2].SessionID)
	}
}

func TestGroupSleepTimerFiresAndResets(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	origDelay := qqGroupSleepDelay
	qqGroupSleepDelay = 300 * time.Millisecond
	t.Cleanup(func() { qqGroupSleepDelay = origDelay })
	sleeps := make(chan string, 4)
	origSleep := qqGroupSleepFn
	qqGroupSleepFn = func(sessionID string) { sleeps <- sessionID }
	t.Cleanup(func() { qqGroupSleepFn = origSleep })

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "m-s1",
		GroupID:  "gsleep",
		Content:  "<@bot-1> 开聊",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)
	<-calls
	time.Sleep(100 * time.Millisecond)
	qqDispatchGroup(groupMsg("m-s2", "gsleep", "继续聊", "u-aaaa1111", "", "alice"), true)

	select {
	case sid := <-sleeps:
		t.Fatalf("新消息应重置复盘 timer,过早触发: %s", sid)
	case <-time.After(250 * time.Millisecond):
	}
	var sid string
	select {
	case sid = <-sleeps:
	case <-time.After(2 * time.Second):
		t.Fatal("突发窗口到点应触发睡前复盘")
	}
	if !strings.HasPrefix(sid, "grp-gsleep-") {
		t.Fatalf("复盘应使用 grp- 突发 sessionID: %q", sid)
	}
	mergeWindowElapsed(t)
	select {
	case extra := <-sleeps:
		t.Fatalf("复盘只应触发一次: %s", extra)
	case <-time.After(150 * time.Millisecond):
	}
	assertNoSend(t, sends)
	var rows []store.Session
	if err := store.DB().Where("session_id = ?", sid).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	if len(rows) != 2 || rows[0].Content != "[老板(主人)(master-o)] 开聊" || rows[1].Content != "[alice(u-aaaa11)] 继续聊" {
		t.Fatalf("复盘会话流水应含 timer 重置后的整批消息: %+v", rows)
	}
}

func TestGroupAtOthersMessageStaysSilent(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	calls := stubAutoLLM(t, "", nil)
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "m-a1",
		GroupID:  "g-ment",
		Content:  "<@bot-1> 来聊",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}},
	}, true)
	<-calls
	mergeWindowElapsed(t)

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "m-a2",
		GroupID:  "g-ment",
		Content:  "<@human-1> 你们聊",
		Author:   &dto.User{ID: "u-bbbb2222", MemberNickname: "bob"},
		Mentions: []*dto.User{{ID: "human-1"}},
	}, true)
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
	assertNoSend(t, sends)
	buf := qqGroupBufSnapshot("g-ment")
	if len(buf) != 2 || buf[1] != "[bob(u-bbbb22)] 你们聊" {
		t.Fatalf("@ 他人消息应入缓冲作上下文: %v", buf)
	}
	var rows []store.Session
	if err := store.DB().Where("group_id = ? AND role = ?", "g-ment", "user").Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	if len(rows) != 2 || rows[1].Content != "[bob(u-bbbb22)] 你们聊" || rows[1].GroupID != "g-ment" || !strings.HasPrefix(rows[1].SessionID, "grp-") {
		t.Fatalf("@ 他人消息应落库且不打扰模型: %+v", rows)
	}
	if rows[0].SessionID != rows[1].SessionID {
		t.Fatalf("@ 他人消息应记入当前突发会话: %q vs %q", rows[0].SessionID, rows[1].SessionID)
	}

	qqDispatchGroup(&dto.WSGroupATMessageData{
		ID:       "m-a3",
		GroupID:  "g-ment2",
		Content:  "<@bot-1> <@human-1> 帮我叫他一声",
		Author:   &dto.User{ID: "master-openid", MemberNickname: "老板"},
		Mentions: []*dto.User{{ID: "bot-1", Bot: true}, {ID: "human-1"}},
	}, true)
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("既 @ 机器人又 @ 他人应照常触发判断")
	}

	qqDispatchGroup(groupMsg("m-a4", "g-ment2", "普通闲聊", "u-cccc3333", "", "carol"), true)
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("active 群普通消息应照常触发判断")
	}
	mergeWindowElapsed(t)
	assertNoCall(t, calls)
}

func TestGroupBurstSessionSwitchAfter30Minutes(t *testing.T) {
	resetQQGroups(t)
	base := time.Date(2026, 11, 19, 21, 0, 0, 0, time.Local)
	sid1 := qqGroupBeginTurn("burstg1", base)
	if !strings.HasPrefix(sid1, "grp-burstg1-") {
		t.Fatalf("突发 sessionID 应为 grp-群前8位-时间戳: %q", sid1)
	}
	if got := qqGroupBeginTurn("burstg1", base.Add(29*time.Minute)); got != sid1 {
		t.Fatalf("30 分钟内应沿用当前突发会话: %q want %q", got, sid1)
	}
	sid2 := qqGroupBeginTurn("burstg1", base.Add(60*time.Minute))
	if sid2 == sid1 || !strings.HasPrefix(sid2, "grp-burstg1-") {
		t.Fatalf("距上条群消息超 30 分钟应切新突发会话: %q", sid2)
	}
	resetQQGroups(t)
}

func TestAutoReplyPrefersBufThenDBThenTool(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	var gotInput string
	calls := 0
	origLLM := qqGroupLLMFn
	qqGroupLLMFn = func(_, input string) (string, error) {
		calls++
		gotInput = input
		return "", nil
	}
	defer func() { qqGroupLLMFn = origLLM }()
	origSend := qqSendGroup
	qqSendGroup = func(string, string, string) error { return nil }
	defer func() { qqSendGroup = origSend }()

	qqGroupAppendBuf("g1", "m1", "master-openid", "[BY易仝(主人)(589E3520)] 你好")
	qqTurnMu.Lock()
	qqGroupAutoReply("g1", "grp-s1", "m1", "你好")
	qqTurnMu.Unlock()
	if calls != 1 || !strings.Contains(gotInput, "[BY易仝(主人)(589E3520)] 你好") {
		t.Fatalf("buf 有内容时应优先用 buf: calls=%d input=%q", calls, gotInput)
	}

	store.LogSessionGroup("grp-s2", "g2", "user", "[ovo(FC6C9AFB)] 库里的旧话")
	qqTurnMu.Lock()
	qqCurrentGroup = ""
	qqGroupAutoReply("g2", "grp-s2", "m2", "在吗")
	qqTurnMu.Unlock()
	if calls != 2 || !strings.Contains(gotInput, "库里的旧话") {
		t.Fatalf("buf 空时应回退查 sessions: calls=%d input=%q", calls, gotInput)
	}

	qqTurnMu.Lock()
	qqCurrentGroup = "g2"
	lines, err := store.GroupSearchUserLines("g2", "旧话", 5)
	qqCurrentGroup = ""
	qqTurnMu.Unlock()
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0], "ovo") {
		t.Fatalf("group_history 数据层查询错误: %v %v", lines, err)
	}
}
