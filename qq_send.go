package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/by-yitong/botgo"
	"github.com/by-yitong/botgo/constant"
	"github.com/by-yitong/botgo/dto"
	"github.com/by-yitong/botgo/log"
	"github.com/by-yitong/botgo/openapi"
	"github.com/by-yitong/botgo/token"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
	"golang.org/x/oauth2"
)

const qqBurstWindow = 30 * time.Minute

type qqConfig struct {
	AppID        string
	Secret       string
	MasterOpenID string
	Sandbox      bool
}

func loadQQConfig() qqConfig {
	cfg := qqConfig{
		AppID:        strings.TrimSpace(os.Getenv("QQ_APPID")),
		Secret:       strings.TrimSpace(os.Getenv("QQ_SECRET")),
		MasterOpenID: strings.TrimSpace(os.Getenv("QQ_MASTER_OPENID")),
	}
	switch strings.TrimSpace(os.Getenv("QQ_SANDBOX")) {
	case "1", "true":
		cfg.Sandbox = true
	}
	return cfg
}

func (c qqConfig) credReady() bool {
	return c.AppID != "" && c.Secret != ""
}

type qqPeer struct {
	history    []responses.ResponseInputItemUnionParam
	sessionID  string
	lastActive time.Time
	timer      *time.Timer
}

type qqState struct {
	peersMu     sync.RWMutex
	peers       map[string]*qqPeer
	seqMu       sync.Mutex
	seq         map[string]uint32
	api         openapi.OpenAPI
	tokenSource oauth2.TokenSource
	sandbox     bool
}

var (
	qq                 = qqState{peers: map[string]*qqPeer{}, seq: map[string]uint32{}}
	qqMasterOpenID     string
	qqTurnMu           sync.Mutex
	qqSendC2C          = qqSendC2CPassive
	qqSendGroup        = qqSendGroupPassive
	qqSendMediaC2C     = qqSendMediaC2CPassive
	qqSendMediaGroup   = qqSendMediaGroupPassive
	qqUploadHTTPClient = &http.Client{Timeout: 30 * time.Second}
	qqModelTurn        = qqTurn
	nowQQ              = time.Now
)

func nextQQSessionID(current string, lastActive, now time.Time) string {
	if current == "" || now.Sub(lastActive) > qqBurstWindow {
		return "qq-" + now.Format("20060102150405")
	}
	return current
}

func (s *qqState) nextMsgSeq(msgID string) uint32 {
	if msgID == "" {
		return 0
	}
	s.seqMu.Lock()
	defer s.seqMu.Unlock()
	s.seq[msgID]++
	return s.seq[msgID]
}

func (s *qqState) peer(openid string) *qqPeer {
	s.peersMu.Lock()
	defer s.peersMu.Unlock()
	p := s.peers[openid]
	if p == nil {
		p = &qqPeer{}
		s.peers[openid] = p
	}
	return p
}

func (s *qqState) masterRecentlyActive(now time.Time, within time.Duration) bool {
	s.peersMu.RLock()
	defer s.peersMu.RUnlock()
	p := s.peers[qqMasterOpenID]
	return p != nil && now.Sub(p.lastActive) < within
}

func (s *qqState) touchPeer(p *qqPeer, now time.Time) {
	s.peersMu.Lock()
	defer s.peersMu.Unlock()
	p.lastActive = now
}

func (p *qqPeer) beginTurn(now time.Time) string {
	p.sessionID = nextQQSessionID(p.sessionID, p.lastActive, now)
	qq.touchPeer(p, now)
	sessionID := p.sessionID
	if p.timer != nil {
		p.timer.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(qqBurstWindow, func() {
		qqTurnMu.Lock()
		defer qqTurnMu.Unlock()
		if p.timer != t {
			return
		}
		p.sessionID = ""
		p.timer = nil
		printToStderr("QQ 突发会话 %s 已 %s 没有新消息,触发睡前复盘", sessionID, qqBurstWindow)
		runSleep(sessionID)
		speakUpOnSessionClose()
	})
	p.timer = t
	return sessionID
}

func speakUpOnSessionClose() {
	pending, err := pendingOutbox()
	if err != nil {
		printToStderr("[收尾] 查想说的话失败: %v", err)
		return
	}
	if len(pending) == 0 {
		return
	}
	printToStderr("[收尾] 有想说的话,趁告别说出口")
	heartbeatWakeFn()
}

func buildQQClient(cfg qqConfig) (openapi.OpenAPI, oauth2.TokenSource, error) {
	botgo.SetLogger(qqSDKLogger{})
	tokenSource := token.NewQQBotTokenSource(&token.QQBotCredentials{
		AppID:     cfg.AppID,
		AppSecret: cfg.Secret,
	})
	ctx := context.Background()
	if err := token.StartRefreshAccessToken(ctx, tokenSource); err != nil {
		return nil, nil, err
	}
	var api openapi.OpenAPI
	if cfg.Sandbox {
		api = botgo.NewSandboxOpenAPI(cfg.AppID, tokenSource)
	} else {
		api = botgo.NewOpenAPI(cfg.AppID, tokenSource)
	}
	return api.WithTimeout(5 * time.Second), tokenSource, nil
}

func qqSendC2CPassive(openid, msgID, content string) error {
	msg := &dto.MessageToCreate{Content: content, MsgType: dto.TextMsg, MsgID: msgID, MsgSeq: qq.nextMsgSeq(msgID)}
	_, err := qq.api.PostC2CMessage(context.Background(), openid, msg)
	return err
}

func qqSendGroupPassive(groupID, msgID, content string) error {
	msg := qqGroupMessageFor(msgID, content)
	if _, err := qq.api.PostGroupMessage(context.Background(), groupID, msg); err != nil {
		fallback := &dto.MessageToCreate{Content: qqStripAtTags(content), MsgType: dto.TextMsg, MsgID: msgID, MsgSeq: qq.nextMsgSeq(msgID)}
		if _, fbErr := qq.api.PostGroupMessage(context.Background(), groupID, fallback); fbErr != nil {
			return err
		}
		printToStderr("[群聊] markdown 消息被拒,已回退纯文本: %v", err)
	}
	return nil
}

var qqAtTagRe = regexp.MustCompile(`<qqbot-at-user id="[^"]*" */?>`)

func qqStripAtTags(text string) string {
	return strings.TrimSpace(qqAtTagRe.ReplaceAllString(text, ""))
}

func qqGroupMessageFor(msgID, content string) *dto.MessageToCreate {
	msg := &dto.MessageToCreate{MsgID: msgID, MsgSeq: qq.nextMsgSeq(msgID)}
	msg.MsgType = dto.MarkdownMsg
	msg.Markdown = &dto.Markdown{Content: qqMarkdownText(content)}
	return msg
}

func qqMarkdownText(content string) string {
	lines := strings.Split(strings.TrimSpace(content), "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n\n")
}

func qqSendMediaC2CPassive(openid, msgID, path string) error {
	fileInfo, err := uploadRichMediaMultipart(false, openid, path)
	if err != nil {
		return err
	}
	return postMediaMessage(false, openid, msgID, fileInfo)
}

func qqSendMediaGroupPassive(groupID, msgID, path string) error {
	fileInfo, err := uploadRichMediaMultipart(true, groupID, path)
	if err != nil {
		return err
	}
	return postMediaMessage(true, groupID, msgID, fileInfo)
}

func postMediaMessage(isGroup bool, target, msgID, fileInfo string) error {
	if qq.tokenSource == nil {
		return fmt.Errorf("QQ tokenSource 未初始化")
	}
	tk, err := qq.tokenSource.Token()
	if err != nil {
		return fmt.Errorf("取 access token 失败: %w", err)
	}
	payload := map[string]any{
		"msg_type": 7,
		"media":    map[string]string{"file_info": fileInfo},
		"msg_id":   msgID,
		"msg_seq":  qq.nextMsgSeq(msgID),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	uriPath := fmt.Sprintf("/v2/users/%s/messages", target)
	if isGroup {
		uriPath = fmt.Sprintf("/v2/groups/%s/messages", target)
	}
	domain := constant.APIDomain
	if qq.sandbox {
		domain = constant.SandBoxAPIDomain
	}
	req, err := http.NewRequest(http.MethodPost, domain+uriPath, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	tokenType := tk.TokenType
	if tokenType == "" {
		tokenType = token.TypeQQBot
	}
	req.Header.Set("Authorization", tokenType+" "+tk.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := qqUploadHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("媒体消息发送状态码 %d: %s", resp.StatusCode, string(respRaw))
	}
	return nil
}

func uploadRichMediaMultipart(isGroup bool, target, path string) (string, error) {
	if qq.tokenSource == nil {
		return "", fmt.Errorf("QQ tokenSource 未初始化")
	}
	tk, err := qq.tokenSource.Token()
	if err != nil {
		return "", fmt.Errorf("取 access token 失败: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		FileType   int    `json:"file_type"`
		SrvSendMsg bool   `json:"srv_send_msg"`
		FileData   string `json:"file_data"`
	}{FileType: 1, SrvSendMsg: false, FileData: base64.StdEncoding.EncodeToString(raw)})
	if err != nil {
		return "", err
	}
	uriPath := fmt.Sprintf("/v2/users/%s/files", target)
	if isGroup {
		uriPath = fmt.Sprintf("/v2/groups/%s/files", target)
	}
	domain := constant.APIDomain
	if qq.sandbox {
		domain = constant.SandBoxAPIDomain
	}
	tokenType := tk.TokenType
	if tokenType == "" {
		tokenType = token.TypeQQBot
	}
	var respRaw []byte
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		req, err := http.NewRequest(http.MethodPost, domain+uriPath, bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", tokenType+" "+tk.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := qqUploadHTTPClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		respRaw, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("富媒体上传状态码 %d: %s", resp.StatusCode, string(respRaw))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("富媒体上传状态码 %d: %s", resp.StatusCode, string(respRaw))
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return "", lastErr
	}
	var parsed struct {
		FileInfo string `json:"file_info"`
	}
	if err := json.Unmarshal(respRaw, &parsed); err != nil {
		return "", err
	}
	if parsed.FileInfo == "" {
		return "", fmt.Errorf("富媒体上传响应缺 file_info: %s", string(respRaw))
	}
	return parsed.FileInfo, nil
}

func qqPushWakeToMaster(content string) error {
	cfg := loadQQConfig()
	if !cfg.credReady() || cfg.MasterOpenID == "" {
		return fmt.Errorf("QQ 凭据或 QQ_MASTER_OPENID 未配置")
	}
	api, _, err := buildQQClient(cfg)
	if err != nil {
		return err
	}
	for _, piece := range splitQQMessages(content) {
		msg := &dto.MessageToCreate{Content: piece, MsgType: dto.TextMsg}
		if _, err := api.PostC2CMessage(context.Background(), cfg.MasterOpenID, msg); err != nil {
			return err
		}
	}
	return nil
}

func qqTurn(history *[]responses.ResponseInputItemUnionParam, instructions, userText string) (string, error) {
	resetMemeQueue()
	ctx := context.Background()
	*history = append(*history, responses.ResponseInputItemParamOfMessage(userText, responses.EasyInputMessageRoleUser))
	for rounds := 0; rounds < maxToolRounds; rounds++ {
		resp, err := llmClient.Responses.New(ctx, responses.ResponseNewParams{
			Model:        modelName,
			Instructions: openai.String(instructions),
			Tools:        tools,
			Input: responses.ResponseNewParamsInputUnion{
				OfInputItemList: *history,
			},
		})
		if err != nil {
			printToStderr("QQ 对话调用模型失败: %v", err)
			return "", err
		}
		text := resp.OutputText()
		var calls []responses.ResponseFunctionToolCall
		for _, item := range resp.Output {
			if item.Type == "function_call" {
				c := item.AsFunctionCall()
				*history = append(*history, responses.ResponseInputItemUnionParam{
					OfFunctionCall: &responses.ResponseFunctionToolCallParam{
						CallID:    c.CallID,
						Name:      c.Name,
						Arguments: c.Arguments,
					},
				})
				calls = append(calls, c)
			}
		}
		if len(calls) == 0 {
			*history = append(*history, responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleAssistant))
			return text, nil
		}
		for _, c := range calls {
			result := runMyTool(c.Name, c.Arguments)
			*history = append(*history, responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: openai.String(c.CallID),
					Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
						OfString: openai.String(result),
					},
				},
			})
		}
	}
	printToStderr("QQ 对话工具调用轮数超限,本轮中止")
	return "", fmt.Errorf("tool round limit exceeded")
}

type qqSDKLogger struct{}

func (qqSDKLogger) Debug(v ...interface{})    { printToStderr("[qq-sdk] %s", fmt.Sprint(v...)) }
func (qqSDKLogger) Info(v ...interface{})     { printToStderr("[qq-sdk] %s", fmt.Sprint(v...)) }
func (qqSDKLogger) Warn(v ...interface{})     { printToStderr("[qq-sdk] %s", fmt.Sprint(v...)) }
func (qqSDKLogger) Error(v ...interface{})    { printToStderr("[qq-sdk] %s", fmt.Sprint(v...)) }
func (qqSDKLogger) Debugf(f string, a ...any) { printToStderr("[qq-sdk] "+f, a...) }
func (qqSDKLogger) Infof(f string, a ...any)  { printToStderr("[qq-sdk] "+f, a...) }
func (qqSDKLogger) Warnf(f string, a ...any)  { printToStderr("[qq-sdk] "+f, a...) }
func (qqSDKLogger) Errorf(f string, a ...any) { printToStderr("[qq-sdk] "+f, a...) }
func (qqSDKLogger) Sync() error               { return nil }

var _ log.Logger = qqSDKLogger{}
