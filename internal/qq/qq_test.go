package qq

import (
	"io"
	"myai/internal/heart"
	"os"
	"testing"

	"errors"
	"github.com/by-yitong/botgo/dto"
	"github.com/openai/openai-go/v3/responses"
	"myai/internal/channel"
	"myai/internal/llm"
	"myai/internal/memory"
	"myai/internal/prompt"
	"myai/internal/store"
	"path/filepath"
	"strings"
	"time"
)

type fakeChannel struct {
	chName   string
	pushable bool
	pushErr  error
	pushed   []string
	startErr error
}

func (f *fakeChannel) Name() string        { return f.chName }
func (f *fakeChannel) Start() error        { return f.startErr }
func (f *fakeChannel) CanPushMaster() bool { return f.pushable }
func (f *fakeChannel) PushMaster(text string) error {
	if f.pushErr != nil {
		return f.pushErr
	}
	f.pushed = append(f.pushed, text)
	return nil
}

func captureStderrText(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	fn()
	w.Close()
	os.Stderr = orig
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	return string(b)
}

func withWakeSpy(t *testing.T) *int {
	t.Helper()
	calls := 0
	orig := heart.WakeFn
	heart.WakeFn = func() { calls++ }
	t.Cleanup(func() { heart.WakeFn = orig })
	return &calls
}

func swapHub(t *testing.T) {
	t.Helper()
	channel.ResetForTest()
	t.Cleanup(func() { channel.ResetForTest() })
}

var (
	errTestModel = errors.New("model fail")
	errTestPush  = errors.New("push fail")
)

func setupQQStore(t *testing.T) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "qq.db"))
	t.Setenv("MEMORY_DIR", t.TempDir())
	if err := store.Init(); err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	if err := memory.Init(); err != nil {
		t.Fatalf("initMemory: %v", err)
	}
	qq = qqState{peers: map[string]*qqPeer{}, seq: map[string]uint32{}}
}

func fakeModelTurn(reply string, err error, captured *string) func(*[]responses.ResponseInputItemUnionParam, string, string) (string, error) {
	return func(_ *[]responses.ResponseInputItemUnionParam, instructions, _ string) (string, error) {
		if captured != nil {
			*captured = instructions
		}
		return reply, err
	}
}

func captureSendsC2C(t *testing.T, sends *[]qqSendRecord) {
	t.Helper()
	qqSendC2C = func(openid, msgID, content string) error {
		*sends = append(*sends, qqSendRecord{to: openid, msgID: msgID, content: content})
		return nil
	}
}

type qqSendRecord struct {
	to      string
	msgID   string
	content string
}

func TestNextMsgSeqIncrementsPerMsgID(t *testing.T) {
	setupQQStore(t)
	if got := qq.nextMsgSeq("m1"); got != 1 {
		t.Fatalf("m1 第一条 seq 应为 1, got %d", got)
	}
	if got := qq.nextMsgSeq("m1"); got != 2 {
		t.Fatalf("m1 第二条 seq 应为 2, got %d", got)
	}
	if got := qq.nextMsgSeq("m1"); got != 3 {
		t.Fatalf("m1 第三条 seq 应为 3, got %d", got)
	}
	if got := qq.nextMsgSeq("m2"); got != 1 {
		t.Fatalf("m2 应从 1 开始, got %d", got)
	}
	if got := qq.nextMsgSeq("m1"); got != 4 {
		t.Fatalf("m1 第四条 seq 应为 4, got %d", got)
	}
	if got := qq.nextMsgSeq(""); got != 0 {
		t.Fatalf("空 msg_id 应返回 0, got %d", got)
	}
}

func TestBurstSessionIDSwitchAfter30Minutes(t *testing.T) {
	base := time.Date(2026, 11, 18, 20, 0, 0, 0, time.Local)
	sid := nextQQSessionID("", base.Add(-time.Hour), base)
	if !strings.HasPrefix(sid, "qq-") || len(sid) <= len("qq-") {
		t.Fatalf("首次会话应有 qq- 前缀加时间戳, got %q", sid)
	}
	if got := nextQQSessionID(sid, base, base.Add(29*time.Minute)); got != sid {
		t.Fatalf("29 分钟内应沿用会话, got %q want %q", got, sid)
	}
	if got := nextQQSessionID(sid, base, base.Add(qqBurstWindow)); got != sid {
		t.Fatalf("恰好 30 分钟不应切换, got %q want %q", got, sid)
	}
	newer := nextQQSessionID(sid, base, base.Add(31*time.Minute))
	if newer == sid || !strings.HasPrefix(newer, "qq-") {
		t.Fatalf("超过 30 分钟应切换带 qq- 前缀的新会话, got %q", newer)
	}
}

func TestC2CStrangerGetsFixedReplyWithoutModel(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origModel := qqModelTurn
	qqModelTurn = fakeModelTurn("", nil, nil)
	defer func() { qqModelTurn = origModel }()

	var sends []qqSendRecord
	origSend := qqSendC2C
	captureSendsC2C(t, &sends)
	defer func() { qqSendC2C = origSend }()

	qqHandleC2C("stranger-openid", "msg-s1", "在吗")
	if len(sends) != 1 {
		t.Fatalf("陌生人应收到一条固定回复, got %d", len(sends))
	}
	if sends[0].content != qqStrangerReply || sends[0].msgID != "msg-s1" || sends[0].to != "stranger-openid" {
		t.Fatalf("固定回复内容/参数不对: %+v", sends[0])
	}
}

func TestC2CMasterGoesThroughModel(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	var gotInstructions string
	origModel := qqModelTurn
	qqModelTurn = fakeModelTurn("主人好呀", nil, &gotInstructions)
	defer func() { qqModelTurn = origModel }()

	var sends []qqSendRecord
	origSend := qqSendC2C
	captureSendsC2C(t, &sends)
	defer func() { qqSendC2C = origSend }()

	qqHandleC2C("master-openid", "msg-m1", "你好")
	if !strings.Contains(gotInstructions, prompt.QQIdentityMaster) {
		t.Fatalf("master 分支提示词应注明主人: %q", gotInstructions)
	}
	if !strings.Contains(gotInstructions, "source=other") {
		t.Fatalf("QQ 提示词应包含记忆纪律: %q", gotInstructions)
	}
	if len(sends) != 1 || sends[0].content != "主人好呀" || sends[0].to != "master-openid" || sends[0].msgID != "msg-m1" {
		t.Fatalf("master 回复不对: %+v", sends)
	}
}

func TestC2CModelFailureSendsFallback(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origModel := qqModelTurn
	qqModelTurn = fakeModelTurn("", errTestModel, nil)
	defer func() { qqModelTurn = origModel }()

	var sends []qqSendRecord
	origSend := qqSendC2C
	captureSendsC2C(t, &sends)
	defer func() { qqSendC2C = origSend }()

	qqHandleC2C("master-openid", "msg-f1", "你好")
	if len(sends) != 1 || sends[0].content != qqModelFailReply {
		t.Fatalf("模型失败应回复兜底话术: %+v", sends)
	}
}

func TestC2CHandlerSafeDefaultWithoutMaster(t *testing.T) {
	setupQQStore(t)
	qqMasterOpenID = ""
	var sends []qqSendRecord
	origSend := qqSendC2C
	captureSendsC2C(t, &sends)
	defer func() { qqSendC2C = origSend }()

	handler := qqC2CHandler()
	data := &dto.WSC2CMessageData{
		ID:      "msg-u1",
		Content: "你好",
		Author:  &dto.User{ID: "someone"},
	}
	if err := handler(nil, data); err != nil {
		t.Fatalf("handler 不应返回错误: %v", err)
	}
	if len(sends) != 0 {
		t.Fatalf("未配置主人时不应回复: %+v", sends)
	}
	if len(qq.peers) != 0 {
		t.Fatalf("未配置主人时不应建会话: %+v", qq.peers)
	}
}

func seedDueMemory(t *testing.T) {
	t.Helper()
	past := time.Now().Add(-time.Hour)
	if err := store.CreateMemory(&store.Memory{Type: "事实", Source: "master", Content: "主人约了爬山", Status: "active", FollowUpAt: &past}); err != nil {
		t.Fatalf("store.CreateMemory: %v", err)
	}
}

func TestWakeWithoutQQKeepsTerminalBehavior(t *testing.T) {
	setupQQStore(t)
	t.Setenv("QQ_APPID", "")
	t.Setenv("QQ_SECRET", "")
	t.Setenv("QQ_MASTER_OPENID", "")
	seedDueMemory(t)

	origLLM := llm.CallLLMFn
	llm.CallLLMFn = func(_, _ string) (string, error) { return "该去爬山了", nil }
	defer func() { llm.CallLLMFn = origLLM }()

	swapHub(t)
	blocked := &fakeChannel{chName: "qq", pushable: false}
	channel.Register(blocked)

	heart.Run()

	if len(blocked.pushed) != 0 {
		t.Fatalf("无可推渠道时不应尝试推送: %+v", blocked.pushed)
	}
	var outbox []store.Outbox
	if err := store.DB().Find(&outbox).Error; err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if len(outbox) != 1 || outbox[0].SentAt == nil {
		t.Fatalf("未配置 QQ 时 wake 应照旧把话置为已发: %+v", outbox)
	}
	var m store.Memory
	if err := store.DB().First(&m).Error; err != nil {
		t.Fatalf("query memory: %v", err)
	}
	if m.FollowUpAt != nil {
		t.Fatalf("说话后应清掉 follow_up_at: %+v", m)
	}
}

func TestWakePushesViaQQWhenConfigured(t *testing.T) {
	setupQQStore(t)
	t.Setenv("QQ_APPID", "app")
	t.Setenv("QQ_SECRET", "sec")
	t.Setenv("QQ_MASTER_OPENID", "master-openid")
	seedDueMemory(t)

	origLLM := llm.CallLLMFn
	llm.CallLLMFn = func(_, _ string) (string, error) { return "该去爬山了", nil }
	defer func() { llm.CallLLMFn = origLLM }()

	swapHub(t)
	qqch := &fakeChannel{chName: "qq", pushable: true}
	channel.Register(qqch)

	heart.Run()

	if len(qqch.pushed) != 1 || qqch.pushed[0] != "该去爬山了" {
		t.Fatalf("应通过 QQ 渠道推送一句: %+v", qqch.pushed)
	}
	var outbox []store.Outbox
	if err := store.DB().Order("id ASC").Find(&outbox).Error; err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if len(outbox) != 1 || outbox[0].SentAt == nil {
		t.Fatalf("推送成功后应置 SentAt: %+v", outbox)
	}
	var m store.Memory
	if err := store.DB().First(&m).Error; err != nil {
		t.Fatalf("query memory: %v", err)
	}
	if m.FollowUpAt != nil {
		t.Fatalf("推送成功后应清 follow_up_at: %+v", m)
	}
}

func TestWakeQQPushFailureKeepsRetry(t *testing.T) {
	setupQQStore(t)
	t.Setenv("QQ_APPID", "app")
	t.Setenv("QQ_SECRET", "sec")
	t.Setenv("QQ_MASTER_OPENID", "master-openid")
	seedDueMemory(t)

	origLLM := llm.CallLLMFn
	llm.CallLLMFn = func(_, _ string) (string, error) { return "该去爬山了", nil }
	defer func() { llm.CallLLMFn = origLLM }()

	swapHub(t)
	channel.Register(&fakeChannel{chName: "qq", pushable: true, pushErr: errTestPush})

	heart.Run()

	var outbox []store.Outbox
	if err := store.DB().Order("id ASC").Find(&outbox).Error; err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if len(outbox) != 1 || outbox[0].SentAt != nil {
		t.Fatalf("推送失败不应置 SentAt: %+v", outbox)
	}
	var m store.Memory
	if err := store.DB().First(&m).Error; err != nil {
		t.Fatalf("query memory: %v", err)
	}
	if m.FollowUpAt == nil {
		t.Fatalf("推送失败应保留 follow_up_at 供下次重试: %+v", m)
	}
}

func TestLoadQQConfigSandbox(t *testing.T) {
	t.Setenv("QQ_APPID", " a1 ")
	t.Setenv("QQ_SECRET", "s1")
	t.Setenv("QQ_MASTER_OPENID", " m1 ")
	t.Setenv("QQ_SANDBOX", "1")
	cfg := loadQQConfig()
	if cfg.AppID != "a1" || cfg.Secret != "s1" || cfg.MasterOpenID != "m1" || !cfg.Sandbox || !cfg.credReady() {
		t.Fatalf("loadQQConfig 解析错误: %+v", cfg)
	}
	t.Setenv("QQ_SANDBOX", "true")
	if !loadQQConfig().Sandbox {
		t.Fatalf("QQ_SANDBOX=true 应开启沙箱")
	}
	t.Setenv("QQ_SANDBOX", "")
	if loadQQConfig().Sandbox {
		t.Fatalf("QQ_SANDBOX 为空不应开启沙箱")
	}
	t.Setenv("QQ_APPID", "")
	if loadQQConfig().credReady() {
		t.Fatalf("缺 AppID 时不应算配置齐全")
	}
}

func TestQQParseGroupAT(t *testing.T) {
	botUser := &dto.User{ID: "bot-1", Bot: true}
	human := &dto.User{ID: "human-1"}
	cases := []struct {
		name     string
		content  string
		mentions []*dto.User
		text     string
		atBot    bool
	}{
		{"at bot", "<@bot-1> 你好", []*dto.User{botUser}, "你好", true},
		{"at human only", "<@human-1> 你们聊", []*dto.User{human}, "你们聊", false},
		{"no prefix", "你们好", nil, "你们好", false},
		{"bot then human", "<@bot-1> <@human-1> 在吗", []*dto.User{botUser, human}, "在吗", true},
		{"no closing bracket", "<@bot-1 你好", nil, "<@bot-1 你好", false},
	}
	for _, c := range cases {
		text, atBot := qqParseGroupAT(c.content, c.mentions)
		if text != c.text || atBot != c.atBot {
			t.Fatalf("%s: got (%q,%v) want (%q,%v)", c.name, text, atBot, c.text, c.atBot)
		}
	}
}

func TestPlainHandlerGroupMessageCreate(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	autoCalls := make(chan [2]string, 8)
	replies := make(chan string, 8)
	replies <- "群里好"
	qqGroupLLMFn = func(instructions, input string) (string, error) {
		autoCalls <- [2]string{instructions, input}
		return <-replies, nil
	}
	defer func() { qqGroupLLMFn = origLLM }()

	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	h := qqPlainHandler()
	raw := []byte(`{"author":{"id":"master-openid"},"content":"<@76ED> 你好","group_id":"group-1","id":"msg-p1","mentions":[{"bot":true,"id":"76ED"}]}`)
	if err := h(&dto.WSPayload{WSPayloadBase: dto.WSPayloadBase{Type: "GROUP_MESSAGE_CREATE"}}, raw); err != nil {
		t.Fatalf("plain handler: %v", err)
	}
	if !qqGroupIsActive("group-1") {
		t.Fatal("@ 机器人应把群置为 active")
	}
	rec := waitForSend(t, sends)
	if rec.content != "群里好" || rec.msgID != "msg-p1" || rec.to != "group-1" {
		t.Fatalf("@ 消息合并后应回复且剥掉前缀: %+v", rec)
	}
	<-autoCalls

	other := []byte(`{"author":{"id":"u2"},"content":"<@human-1> 你们聊","group_id":"group-1","id":"msg-p2","mentions":[{"bot":false,"id":"human-1"}]}`)
	if err := h(&dto.WSPayload{WSPayloadBase: dto.WSPayloadBase{Type: "GROUP_MESSAGE_CREATE"}}, other); err != nil {
		t.Fatalf("plain handler: %v", err)
	}
	mergeWindowElapsed(t)
	assertNoCall(t, autoCalls)
	assertNoSend(t, sends)
	buf := qqGroupBufSnapshot("group-1")
	if len(buf) != 2 || buf[1] != "[u2(u2)] 你们聊" {
		t.Fatalf("@ 他人消息应入缓冲且不触发模型: %v", buf)
	}
	var others []store.Session
	if err := store.DB().Where("group_id = ? AND role = ?", "group-1", "user").Order("id ASC").Find(&others).Error; err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	if len(others) != 2 || others[1].Content != "[u2(u2)] 你们聊" || !strings.HasPrefix(others[1].SessionID, "grp-") {
		t.Fatalf("@ 他人消息应直接落库为 grp- 记录: %+v", others)
	}

	plain := []byte(`{"author":{"id":"u2"},"content":"日常灌水","group_id":"group-cold","id":"msg-p3"}`)
	if err := h(&dto.WSPayload{WSPayloadBase: dto.WSPayloadBase{Type: "GROUP_MESSAGE_CREATE"}}, plain); err != nil {
		t.Fatalf("plain handler: %v", err)
	}
	if err := h(&dto.WSPayload{WSPayloadBase: dto.WSPayloadBase{Type: "C2C_MESSAGE_CREATE"}}, raw); err != nil {
		t.Fatalf("plain handler: %v", err)
	}
	assertNoCall(t, autoCalls)
	assertNoSend(t, sends)
	cold := qqGroupBufSnapshot("group-cold")
	if len(cold) != 1 || cold[0] != "[u2(u2)] 日常灌水" {
		t.Fatalf("非 active 群消息仍应入缓冲: %v", cold)
	}
}

func TestPlainHandlerUnwrapsOuterFrame(t *testing.T) {
	setupQQStore(t)
	resetQQGroups(t)
	shrinkMergeWindow(t)
	qqMasterOpenID = "master-openid"
	defer func() { qqMasterOpenID = "" }()

	origLLM := qqGroupLLMFn
	autoCalls := make(chan [2]string, 8)
	qqGroupLLMFn = func(instructions, input string) (string, error) {
		autoCalls <- [2]string{instructions, input}
		return "来了", nil
	}
	defer func() { qqGroupLLMFn = origLLM }()

	origSend := qqSendGroup
	sends := stubGroupSend(t)
	defer func() { qqSendGroup = origSend }()

	outer := []byte(`{"op":0,"s":2,"t":"GROUP_MESSAGE_CREATE","id":"GROUP_MESSAGE_CREATE:x","d":{"author":{"id":"master-openid"},"content":"<@76ED> 你好","group_id":"group-1","id":"msg-f1","mentions":[{"bot":true,"id":"76ED"}]}}`)
	h := qqPlainHandler()
	if err := h(&dto.WSPayload{WSPayloadBase: dto.WSPayloadBase{Type: "GROUP_MESSAGE_CREATE"}}, outer); err != nil {
		t.Fatalf("外层帧处理: %v", err)
	}
	rec := waitForSend(t, sends)
	if rec.content != "来了" || rec.msgID != "msg-f1" {
		t.Fatalf("外层帧应能解析并在合并后回复: %+v", rec)
	}
	<-autoCalls
}
