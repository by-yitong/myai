package chat

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/openai/openai-go/v3/responses"

	"myai/internal/image"
	"myai/internal/llm"
	"myai/internal/memory"
	"myai/internal/prompt"
	"myai/internal/reflection"
	"myai/internal/skills"
	"myai/internal/store"
	"myai/internal/tools"
)

const maxToolRounds = 10

var history []responses.ResponseInputItemUnionParam

func newSessionID() string {
	return time.Now().Format("20060102150405")
}

func Run() {
	sessionID := newSessionID()
	history = nil
	fmt.Println("会话开始 SessionID =", sessionID, "(exit 或 Ctrl+D 睡前复盘退出,Ctrl+C 直接退出)")

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	go func() {
		<-interrupt
		os.Exit(0)
	}()

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	failStreak := 0
	for {
		fmt.Print("> ")
		if !scanner.Scan() {
			fmt.Println()
			reflection.RunSleep(sessionID)
			return
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}
		if input == "exit" {
			reflection.RunSleep(sessionID)
			return
		}
		if err := turn(sessionID, input); err != nil {
			failStreak++
			if failStreak >= 3 {
				fmt.Fprintln(os.Stderr, "已连续 3 次调用失败,请检查 .env 里的 API_KEY / BASE_URL / MODEL")
			}
			continue
		}
		failStreak = 0
	}
}

func turn(sessionID, userText string) error {
	image.ResetQueue()
	history = append(history, responses.ResponseInputItemParamOfMessage(userText, responses.EasyInputMessageRoleUser))
	store.LogSession(sessionID, "user", userText)

	text, err := llm.Respond(&history, memory.ReadCore()+"\n"+skills.Prompt()+prompt.ChatRules, tools.Defs, tools.Run, maxToolRounds)
	if err != nil {
		fmt.Fprintf(os.Stderr, "调用模型失败: %v\n", err)
		return err
	}
	if text != "" {
		fmt.Println(text)
		store.LogSession(sessionID, "assistant", text)
	}
	sendQueuedMemes(sessionID)
	return nil
}

func sendQueuedMemes(sessionID string) {
	for _, path := range image.DrainQueue() {
		fmt.Println("[表情包]", path, "sessionID=", sessionID)
	}
}
