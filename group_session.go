package main

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	qqGroupBufLimit     = 12
	qqGroupRetireMark   = "[退下]"
	qqGroupActiveWindow = 10 * time.Minute
)

var (
	qqGroupMergeWindow = 6 * time.Second
	qqGroupSleepDelay  = qqBurstWindow
	qqGroupSleepFn     = runSleep
)

type qqGroupSession struct {
	active         bool
	lastHit        time.Time
	timer          *time.Timer
	mergeTimer     *time.Timer
	sleepTimer     *time.Timer
	burstSessionID string
	lastGroupMsg   time.Time
	mergeSeq       int
	pendingFrom    int
	buf            []string
	bufMsgIDs      []string
	bufLogged      []bool
	knownOpenIDs   map[string]string
}

var (
	qqGroups         = map[string]*qqGroupSession{}
	qqGroupsMu       sync.Mutex
	qqGroupMentionRe = regexp.MustCompile(`<@!?([^>]+)>`)
)

func qqGroupSessionLocked(groupID string) *qqGroupSession {
	s := qqGroups[groupID]
	if s == nil {
		s = &qqGroupSession{}
		qqGroups[groupID] = s
	}
	return s
}

func qqGroupSetActive(groupID string) {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroupSessionLocked(groupID)
	s.active = true
	s.lastHit = time.Now()
	if s.timer != nil {
		s.timer.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(qqGroupActiveWindow, func() {
		qqGroupsMu.Lock()
		defer qqGroupsMu.Unlock()
		if s.timer != t || !s.active || qqGroups[groupID] != s {
			return
		}
		qqGroupIdleLocked(s)
		printToStderr("[群聊] %s 无人理会,回到待命", groupID)
	})
	s.timer = t
}

func qqGroupIdleLocked(s *qqGroupSession) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.mergeTimer != nil {
		s.mergeTimer.Stop()
		s.mergeTimer = nil
	}
	s.active = false
}

func qqGroupSleepCancelLocked(s *qqGroupSession) {
	if s.sleepTimer != nil {
		s.sleepTimer.Stop()
		s.sleepTimer = nil
	}
}

func qqGroupIdle(groupID string) {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroups[groupID]
	if s == nil {
		return
	}
	qqGroupIdleLocked(s)
}

func qqGroupExpire(groupID string) {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroups[groupID]
	if s == nil || !s.active {
		return
	}
	qqGroupIdleLocked(s)
	printToStderr("[群聊] %s 无人理会,回到待命", groupID)
}

func qqGroupIsActive(groupID string) bool {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroups[groupID]
	return s != nil && s.active
}

func qqGroupAppendLocked(s *qqGroupSession, msgID, openid, line string, logged bool) {
	s.buf = append(s.buf, line)
	s.bufMsgIDs = append(s.bufMsgIDs, msgID)
	s.bufLogged = append(s.bufLogged, logged)
	if p := qqOpenIDPrefix(openid); p != "" {
		if s.knownOpenIDs == nil {
			s.knownOpenIDs = map[string]string{}
		}
		s.knownOpenIDs[p] = openid
	}
	if len(s.buf) > qqGroupBufLimit {
		drop := len(s.buf) - qqGroupBufLimit
		s.buf = s.buf[drop:]
		s.bufMsgIDs = s.bufMsgIDs[drop:]
		s.bufLogged = s.bufLogged[drop:]
		s.pendingFrom -= drop
		if s.pendingFrom < 0 {
			s.pendingFrom = 0
		}
	}
}

func qqGroupAppendBuf(groupID, msgID, openid, line string) {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	qqGroupAppendLocked(qqGroupSessionLocked(groupID), msgID, openid, line, false)
}

func qqGroupBeginTurnLocked(groupID string, s *qqGroupSession, now time.Time) string {
	if s.burstSessionID == "" || now.Sub(s.lastGroupMsg) > qqBurstWindow {
		s.burstSessionID = "grp-" + qqOpenIDPrefix(groupID) + "-" + now.Format("20060102150405")
	}
	s.lastGroupMsg = now
	qqGroupArmSleepLocked(groupID, s)
	return s.burstSessionID
}

func qqGroupBeginTurn(groupID string, now time.Time) string {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	return qqGroupBeginTurnLocked(groupID, qqGroupSessionLocked(groupID), now)
}

func qqGroupArmSleepLocked(groupID string, s *qqGroupSession) {
	if s.sleepTimer != nil {
		s.sleepTimer.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(qqGroupSleepDelay, func() {
		qqTurnMu.Lock()
		defer qqTurnMu.Unlock()
		qqGroupsMu.Lock()
		if s.sleepTimer != t || qqGroups[groupID] != s {
			qqGroupsMu.Unlock()
			return
		}
		s.sleepTimer = nil
		sessionID := s.burstSessionID
		s.burstSessionID = ""
		qqGroupsMu.Unlock()
		qqGroupSleepFn(sessionID)
		printToStderr("[群聊] %s 突发会话已复盘", groupID)
	})
	s.sleepTimer = t
}

func qqGroupRecordOther(groupID, msgID, openid, line string) {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroupSessionLocked(groupID)
	qqGroupAppendLocked(s, msgID, openid, line, true)
	sessionID := qqGroupBeginTurnLocked(groupID, s, time.Now())
	logSessionGroup(sessionID, groupID, "user", line)
}

func qqGroupBufSnapshot(groupID string) []string {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroups[groupID]
	if s == nil {
		return nil
	}
	out := make([]string, len(s.buf))
	copy(out, s.buf)
	return out
}

func qqOpenIDPrefix(openid string) string {
	runes := []rune(openid)
	if len(runes) > 8 {
		runes = runes[:8]
	}
	return string(runes)
}

func qqGroupSpeakerLabel(openid, memberNickname, username string) string {
	name := strings.TrimSpace(memberNickname)
	if name == "" {
		name = strings.TrimSpace(username)
	}
	if name == "" {
		name = qqOpenIDPrefix(openid)
	}
	if openid == qqMasterOpenID {
		name += "(主人)"
	}
	return "[" + name + "(" + qqOpenIDPrefix(openid) + ")]"
}

func qqGroupArmMerge(groupID string) {
	qqGroupsMu.Lock()
	defer qqGroupsMu.Unlock()
	s := qqGroupSessionLocked(groupID)
	if s.mergeTimer != nil {
		return
	}
	s.mergeSeq++
	seq := s.mergeSeq
	s.mergeTimer = time.AfterFunc(qqGroupMergeWindow, func() {
		qqGroupMergeFlush(groupID, s, seq)
	})
}

func qqGroupMergeFlush(groupID string, s *qqGroupSession, seq int) {
	qqTurnMu.Lock()
	defer qqTurnMu.Unlock()

	qqGroupsMu.Lock()
	if qqGroups[groupID] != s || s.mergeTimer == nil || s.mergeSeq != seq {
		qqGroupsMu.Unlock()
		return
	}
	s.mergeTimer = nil
	if s.pendingFrom >= len(s.buf) {
		qqGroupsMu.Unlock()
		return
	}
	msgID := s.bufMsgIDs[len(s.buf)-1]
	var newLines []string
	for i := s.pendingFrom; i < len(s.buf); i++ {
		if !s.bufLogged[i] {
			newLines = append(newLines, s.buf[i])
			s.bufLogged[i] = true
		}
	}
	s.pendingFrom = len(s.buf)
	active := s.active
	sessionID := s.burstSessionID
	if sessionID == "" {
		sessionID = qqGroupBeginTurnLocked(groupID, s, time.Now())
	} else {
		qqGroupArmSleepLocked(groupID, s)
	}
	qqGroupsMu.Unlock()

	for _, line := range newLines {
		logSessionGroup(sessionID, groupID, "user", line)
	}
	if !active {
		return
	}
	qqGroupAutoReply(groupID, sessionID, msgID, strings.Join(newLines, "\n"))
}

var qqGroupSpeakerRe = regexp.MustCompile(`^\[([^\[\]]+)\(([^()\[\]]+)\)\]`)

func qqGroupSenderNames(text string) []string {
	seen := map[string]bool{}
	var names []string
	for _, line := range strings.Split(text, "\n") {
		m := qqGroupSpeakerRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		name := m[1] + "(" + m[2] + ")"
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func qqGroupAutoPromptFor(text string) string {
	prompt := groupAutoPrompt
	if names := qqGroupSenderNames(text); len(names) > 0 {
		prompt += "\n\n这次打扰你的一批新消息来自:" + strings.Join(names, "、") + "。你是在回这些人的话,回复里的\"你/您\"只能指这些发言人,不要把记录里的其他人当成现在的说话对象。"
	}
	return prompt
}

func qqGroupAutoReply(groupID, sessionID, msgID, text string) {
	context := qqGroupBufSnapshot(groupID)
	if len(context) == 0 {
		dbLines, err := groupRecentUserLines(groupID, 12)
		if err != nil {
			printToStderr("[群聊] %s 查近期记录失败: %v", groupID, err)
		}
		context = dbLines
	}
	if len(context) == 0 {
		return
	}
	input := strings.Join(context, "\n")
	myRecent, err := groupRecentAssistantLines(groupID, 6)
	if err != nil {
		printToStderr("[群聊] %s 查自己的近期回复失败: %v", groupID, err)
	}
	if len(myRecent) > 0 {
		input += "\n\n你最近已经说过的话(不要换汤不换药地重复):\n" + strings.Join(myRecent, "\n")
	}
	old := qqCurrentGroup
	qqCurrentGroup = groupID
	defer func() { qqCurrentGroup = old }()
	reply, err := qqGroupLLMFn(qqGroupAutoPromptFor(text), input)
	if err != nil {
		printToStderr("[群聊] %s 自动参与判断调用模型失败: %v", groupID, err)
		return
	}
	reply = strings.TrimSpace(reply)
	if strings.Contains(reply, qqGroupRetireMark) {
		reply = strings.TrimSpace(strings.ReplaceAll(reply, qqGroupRetireMark, ""))
		if reply != "" {
			qqSendSplitGroup(groupID, msgID, sessionID, reply)
		}
		qqGroupsMu.Lock()
		if s := qqGroups[groupID]; s != nil {
			qqGroupIdleLocked(s)
			qqGroupSleepCancelLocked(s)
		}
		qqGroupsMu.Unlock()
		printToStderr("[群聊] %s 已退下", groupID)
		return
	}
	if reply == "" {
		return
	}
	if qqSendSplitGroup(groupID, msgID, sessionID, reply) != nil {
		return
	}
	qqGroupSetActive(groupID)
}

func qqSendSplitGroup(groupID, msgID, sessionID, reply string) error {
	var firstErr error
	for _, piece := range splitQQMessages(reply) {
		logSessionGroup(sessionID, groupID, "assistant", piece)
		if err := qqSendGroup(groupID, msgID, fixGroupMentions(piece, groupID)); err != nil && firstErr == nil {
			printToStderr("QQ 消息发送失败 GroupID=%s: %v", groupID, err)
			firstErr = err
		}
	}
	return firstErr
}

func fixGroupMentions(text, groupID string) string {
	if !strings.Contains(text, "<@") {
		return text
	}
	qqGroupsMu.Lock()
	var known map[string]string
	if s := qqGroups[groupID]; s != nil && len(s.knownOpenIDs) > 0 {
		known = make(map[string]string, len(s.knownOpenIDs))
		for prefix, full := range s.knownOpenIDs {
			known[prefix] = full
		}
	}
	qqGroupsMu.Unlock()
	out := qqGroupMentionRe.ReplaceAllStringFunc(text, func(tag string) string {
		id := qqGroupMentionRe.FindStringSubmatch(tag)[1]
		if len([]rune(id)) != 32 {
			full, ok := known[id]
			if !ok {
				return ""
			}
			id = full
		}
		return `<qqbot-at-user id="` + id + `" />`
	})
	return strings.TrimSpace(out)
}

var (
	qqCurrentGroup string
	qqGroupLLMFn   = groupLLMWithTools
)
