package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

var (
	llmClient openai.Client
	modelName string
	history   []responses.ResponseInputItemUnionParam
	callLLMFn = callLLM
)

func initLLM() {
	llmClient = openai.NewClient(
		option.WithAPIKey(os.Getenv("API_KEY")),
		option.WithBaseURL(os.Getenv("BASE_URL")),
	)
	modelName = os.Getenv("MODEL")
}

func callLLM(instructions, input string) (string, error) {
	ctx := context.Background()
	resp, err := llmClient.Responses.New(ctx, responses.ResponseNewParams{
		Model:        modelName,
		Instructions: openai.String(instructions),
		Input: responses.ResponseNewParamsInputUnion{
			OfInputItemList: []responses.ResponseInputItemUnionParam{
				responses.ResponseInputItemParamOfMessage(input, responses.EasyInputMessageRoleUser),
			},
		},
	})
	if err != nil {
		return "", err
	}
	return resp.OutputText(), nil
}

func newSessionID() string {
	return time.Now().Format("20060102150405")
}

const maxToolRounds = 10

func runChat() {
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
			runSleep(sessionID)
			return
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}
		if input == "exit" {
			runSleep(sessionID)
			return
		}
		if err := chatTurn(sessionID, input); err != nil {
			failStreak++
			if failStreak >= 3 {
				fmt.Fprintln(os.Stderr, "已连续 3 次调用失败,请检查 .env 里的 API_KEY / BASE_URL / MODEL")
			}
			continue
		}
		failStreak = 0
	}
}

func chatTurn(sessionID, userText string) error {
	resetMemeQueue()
	ctx := context.Background()
	history = append(history, responses.ResponseInputItemParamOfMessage(userText, responses.EasyInputMessageRoleUser))
	logSession(sessionID, "user", userText)

	for rounds := 0; rounds < maxToolRounds; rounds++ {
		resp, err := llmClient.Responses.New(ctx, responses.ResponseNewParams{
			Model:        modelName,
			Instructions: openai.String(readCore() + "\n" + chatRules),
			Tools:        tools,
			Input: responses.ResponseNewParamsInputUnion{
				OfInputItemList: history,
			},
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "调用模型失败: %v\n", err)
			return err
		}

		text := resp.OutputText()
		var calls []responses.ResponseFunctionToolCall
		for _, item := range resp.Output {
			if item.Type == "function_call" {
				c := item.AsFunctionCall()
				history = append(history, responses.ResponseInputItemUnionParam{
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
			if text != "" {
				fmt.Println(resp.ID, text)
				logSession(sessionID, "assistant", text)
			}
			history = append(history, responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleAssistant))
			return nil
		}

		for _, c := range calls {
			result := runMyTool(c.Name, c.Arguments)
			history = append(history, responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: openai.String(c.CallID),
					Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
						OfString: openai.String(result),
					},
				},
			})
		}
	}
	fmt.Fprintln(os.Stderr, "工具调用轮数超限,本轮中止")
	return fmt.Errorf("tool round limit exceeded")
}

func groupLLMWithTools(instructions, input string) (string, error) {
	ctx := context.Background()
	items := []responses.ResponseInputItemUnionParam{
		responses.ResponseInputItemParamOfMessage(input, responses.EasyInputMessageRoleUser),
	}
	for rounds := 0; rounds < 3; rounds++ {
		resp, err := llmClient.Responses.New(ctx, responses.ResponseNewParams{
			Model:        modelName,
			Instructions: openai.String(instructions),
			Tools:        tools,
			Input: responses.ResponseNewParamsInputUnion{
				OfInputItemList: items,
			},
		})
		if err != nil {
			return "", err
		}
		if text := resp.OutputText(); text != "" {
			return text, nil
		}
		var calls []responses.ResponseFunctionToolCall
		for _, item := range resp.Output {
			if item.Type == "function_call" {
				c := item.AsFunctionCall()
				items = append(items, responses.ResponseInputItemUnionParam{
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
			return "", nil
		}
		for _, c := range calls {
			result := runMyTool(c.Name, c.Arguments)
			items = append(items, responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: openai.String(c.CallID),
					Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{
						OfString: openai.String(result),
					},
				},
			})
		}
	}
	return "", nil
}
