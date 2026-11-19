package qq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/by-yitong/botgo"
	"github.com/by-yitong/botgo/dto"
	"github.com/by-yitong/botgo/event"

	"myai/internal/channel"

	"myai/internal/image"
	"myai/internal/logx"
	"myai/internal/memory"
	"myai/internal/prompt"
	"myai/internal/skills"
	"myai/internal/store"
)

const (
	qqStrangerReply  = "我只和我的主人聊"
	qqModelFailReply = "我这会儿脑子有点乱,稍后再说"
	qqChannelName    = "qq"
)

type qqChannel struct {
	cfg qqConfig
}

func (c *qqChannel) Name() string {
	return qqChannelName
}

func Mount() bool {
	cfg := loadQQConfig()
	if !cfg.credReady() {
		return false
	}
	if channel.Find(qqChannelName) != nil {
		return true
	}
	channel.Register(&qqChannel{cfg: cfg})
	return true
}

func MasterRecentlyActive(now time.Time, within time.Duration) bool {
	return qq.masterRecentlyActive(now, within)
}

func (c *qqChannel) Start() error {
	qqMasterOpenID = c.cfg.MasterOpenID
	if qqMasterOpenID == "" {
		logx.PrintToStderr("尚未配置 QQ_MASTER_OPENID:每条来信的 openid 会打印到这里,确认主人后填入 .env 的 QQ_MASTER_OPENID;确认前不会回复任何消息、不调模型")
	}
	api, tokenSource, err := buildQQClient(c.cfg)
	if err != nil {
		return fmt.Errorf("初始化 QQ 机器人失败: %w", err)
	}
	qq.api = api
	qq.tokenSource = tokenSource
	qq.sandbox = c.cfg.Sandbox
	wsInfo, err := api.WS(context.Background(), nil, "")
	if err != nil {
		return fmt.Errorf("获取 QQ websocket 接入点失败: %w", err)
	}
	intent := event.RegisterHandlers(
		event.ReadyHandler(func(_ *dto.WSPayload, data *dto.WSReadyData) {
			logx.PrintToStderr("QQ websocket 已连接,session=%s", data.SessionID)
		}),
		event.ErrorNotifyHandler(func(err error) {
			logx.PrintToStderr("QQ websocket 连接异常(SDK 会按错误类型自动 resume 或重连): %v", err)
		}),
		qqC2CHandler(),
		qqGroupHandler(),
		qqPlainHandler(),
	)
	logx.PrintToStderr("QQ 渠道已启动: AppID=%s 沙箱=%v", c.cfg.AppID, c.cfg.Sandbox)
	go func() {
		if err := botgo.NewSessionManager().Start(wsInfo, tokenSource, &intent); err != nil {
			logx.PrintToStderr("QQ websocket 会话管理器退出: %v", err)
		}
	}()
	return nil
}

func (c *qqChannel) CanPushMaster() bool {
	return c.cfg.credReady() && c.cfg.MasterOpenID != ""
}

func (c *qqChannel) PushMaster(text string) error {
	return qqPushWakeToMaster(text)
}

func qqC2CHandler() event.C2CMessageEventHandler {
	return func(pl *dto.WSPayload, data *dto.WSC2CMessageData) error {
		if data == nil || data.Author == nil {
			return nil
		}
		if pl != nil {
			data.Content = qqWithRef(data.Content, qqRefContent(pl.RawMessage))
		}
		openid := strings.TrimSpace(data.Author.ID)
		text := qqTextWithAttachments(data.Content, data.Attachments)
		if openid == "" || text == "" {
			return nil
		}
		if qqMasterOpenID == "" {
			logx.PrintToStderr("收到 C2C 来信 openid=%s 内容=%q", openid, text)
			logx.PrintToStderr("确认主人后填入 .env 的 QQ_MASTER_OPENID;确认前不回复、不调模型")
			return nil
		}
		go qqHandleC2C(openid, data.ID, text)
		return nil
	}
}

func qqTextWithAttachments(content string, attachments []*dto.MessageAttachment) string {
	text := qqCleanFaceTags(strings.TrimSpace(content))
	if len(attachments) == 0 {
		return text
	}
	imgCtx := image.AttachmentContext(attachments)
	if imgCtx == "" {
		return text
	}
	if text == "" {
		return imgCtx
	}
	return text + "\n" + imgCtx
}

var (
	qqFaceTagRe   = regexp.MustCompile(`<faceType=[^>]*>`)
	qqFaceExtRe   = regexp.MustCompile(`ext="([^"]*)"`)
	qqMaxMessages = 8
)

func qqCleanFaceTags(text string) string {
	if !strings.Contains(text, "<faceType=") {
		return text
	}
	return qqFaceTagRe.ReplaceAllStringFunc(text, func(tag string) string {
		m := qqFaceExtRe.FindStringSubmatch(tag)
		if m == nil {
			return ""
		}
		raw, err := base64.StdEncoding.DecodeString(m[1])
		if err != nil {
			return ""
		}
		var face struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &face); err != nil || strings.TrimSpace(face.Text) == "" {
			return ""
		}
		return face.Text
	})
}

func splitQQMessages(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	if len(out) <= qqMaxMessages {
		return out
	}
	if merged := strings.TrimSpace(strings.Join(out, "\n")); merged != "" {
		return []string{merged}
	}
	return nil
}

var qqMentionTagRe = regexp.MustCompile(`^<@!?[^>]+>`)

func qqParseGroupAT(content string, mentions []*dto.User) (string, bool) {
	text := strings.TrimSpace(content)
	if !strings.HasPrefix(text, "<@") {
		return text, false
	}
	atBot := false
	for qqMentionTagRe.MatchString(text) {
		end := strings.IndexByte(text, '>')
		id := strings.TrimPrefix(text[2:end], "!")
		text = strings.TrimSpace(text[end+1:])
		for _, m := range mentions {
			if m != nil && m.Bot && m.ID == id {
				atBot = true
			}
		}
	}
	return text, atBot
}

func qqGroupAtOthers(mentions []*dto.User, atBot bool) bool {
	for _, m := range mentions {
		if m == nil || strings.TrimSpace(m.ID) == "" || m.Bot {
			continue
		}
		return true
	}
	if atBot {
		return false
	}
	for _, m := range mentions {
		if m == nil || strings.TrimSpace(m.ID) == "" {
			continue
		}
		return true
	}
	return false
}

func qqGroupHandler() event.GroupATMessageEventHandler {
	return func(pl *dto.WSPayload, data *dto.WSGroupATMessageData) error {
		if data == nil || data.Author == nil {
			return nil
		}
		if pl != nil {
			data.Content = qqWithRef(data.Content, qqRefContent(pl.RawMessage))
		}
		qqDispatchGroup(data, false)
		return nil
	}
}

func qqPlainHandler() event.PlainEventHandler {
	return func(pl *dto.WSPayload, message []byte) error {
		if pl == nil || pl.Type != "GROUP_MESSAGE_CREATE" {
			return nil
		}
		var data dto.WSGroupATMessageData
		if err := json.Unmarshal(message, &data); err != nil || data.Author == nil {
			var frame struct {
				D json.RawMessage `json:"d"`
			}
			if err := json.Unmarshal(message, &frame); err != nil || len(frame.D) == 0 {
				logx.PrintToStderr("解析群消息失败: %v", err)
				return nil
			}
			if err := json.Unmarshal(frame.D, &data); err != nil {
				logx.PrintToStderr("解析群消息 d 失败: %v", err)
				return nil
			}
		}
		data.Content = qqWithRef(data.Content, qqRefContent(message))
		qqDispatchGroup(&data, true)
		return nil
	}
}

func qqRefContent(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var ev struct {
		MsgElements []struct {
			Content string `json:"content"`
		} `json:"msg_elements"`
	}
	dBytes := raw
	if json.Unmarshal(dBytes, &ev) != nil || len(ev.MsgElements) == 0 {
		var frame struct {
			D json.RawMessage `json:"d"`
		}
		if json.Unmarshal(raw, &frame) != nil || len(frame.D) == 0 {
			return ""
		}
		if json.Unmarshal(frame.D, &ev) != nil || len(ev.MsgElements) == 0 {
			return ""
		}
	}
	for _, e := range ev.MsgElements {
		if c := strings.TrimSpace(e.Content); c != "" {
			return c
		}
	}
	return ""
}

func qqWithRef(content, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return content
	}
	text := strings.TrimSpace(content)
	if text == "" {
		return "[引用] " + ref
	}
	return text + "\n[引用] " + ref
}

func qqDispatchGroup(data *dto.WSGroupATMessageData, requireAt bool) {
	if data == nil || data.Author == nil {
		return
	}
	openid := strings.TrimSpace(data.Author.ID)
	groupID := strings.TrimSpace(data.GroupID)
	rawText, atBot := qqParseGroupAT(data.Content, data.Mentions)
	text := qqTextWithAttachments(rawText, data.Attachments)
	if openid == "" || groupID == "" {
		return
	}
	if !requireAt {
		atBot = true
	}
	if text == "" {
		if !atBot {
			return
		}
		text = "[只@了你,没说话]"
	}
	if qqMasterOpenID == "" {
		logx.PrintToStderr("收到群来信 openid=%s 群=%s 内容=%q", openid, groupID, text)
		logx.PrintToStderr("确认主人后填入 .env 的 QQ_MASTER_OPENID;确认前不回复、不调模型")
		return
	}
	line := qqGroupSpeakerLabel(openid, data.Author.MemberNickname, data.Author.Username) + " " + text
	if !atBot && qqGroupAtOthers(data.Mentions, atBot) {
		qqGroupRecordOther(groupID, data.ID, openid, line)
		return
	}
	qqGroupAppendBuf(groupID, data.ID, openid, line)
	if atBot {
		qqGroupSetActive(groupID)
	} else if !qqGroupIsActive(groupID) {
		return
	}
	qqGroupBeginTurn(groupID, time.Now())
	qqGroupArmMerge(groupID)
}

func qqHandleC2C(openid, msgID, text string) {
	qqTurnMu.Lock()
	defer qqTurnMu.Unlock()
	p := qq.peer(openid)
	sessionID := p.beginTurn(nowQQ())
	store.LogSession(sessionID, "user", text)
	if openid != qqMasterOpenID {
		store.LogSession(sessionID, "assistant", qqStrangerReply)
		if err := qqSendC2C(openid, msgID, qqStrangerReply); err != nil {
			logx.PrintToStderr("QQ 回复陌生人失败 openid=%s: %v", openid, err)
		}
		return
	}
	store.ResetUnreadStreak()
	if store.MasterSleeping() {
		store.ClearMasterStatus()
		logx.PrintToStderr("[QQ] 主人来消息了,睡觉状态已清除")
	}
	reply, err := qqModelTurn(&p.history, memory.ReadCore()+"\n"+skills.Prompt()+prompt.QQChatRules+"\n"+prompt.QQIdentityMaster, text)
	qqFinishTurn(func(text string) error { return qqSendC2C(openid, msgID, text) }, func(path string) error { return qqSendMediaC2C(openid, msgID, path) }, sessionID, reply, err)
}

func qqFinishTurn(send func(string) error, sendMedia func(string) error, sessionID, reply string, err error) {
	if err != nil {
		reply = qqModelFailReply
	}
	for _, piece := range splitQQMessages(reply) {
		store.LogSession(sessionID, "assistant", piece)
		if sendErr := send(piece); sendErr != nil {
			logx.PrintToStderr("QQ 消息发送失败 SessionID=%s: %v", sessionID, sendErr)
		}
	}
	qqSendQueuedMemes(sendMedia, sessionID)
}

func qqSendQueuedMemes(sendMedia func(string) error, sessionID string) {
	for _, path := range image.DrainQueue() {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() > image.QQImageMaxBytes {
			logx.PrintToStderr("QQ 表情包跳过(不存在或超过 10MB) SessionID=%s path=%s: %v", sessionID, path, err)
			continue
		}
		if sendMedia == nil {
			continue
		}
		if err := sendMedia(path); err != nil {
			logx.PrintToStderr("QQ 图片发送失败 SessionID=%s path=%s: %v", sessionID, path, err)
		}
	}
}
