package llm

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

var (
	Client    openai.Client
	ModelName string
	CallLLMFn = Call
)

func Init() {
	Client = openai.NewClient(
		option.WithAPIKey(os.Getenv("API_KEY")),
		option.WithBaseURL(os.Getenv("BASE_URL")),
	)
	ModelName = os.Getenv("MODEL")
}

func Call(instructions, input string) (string, error) {
	ctx := context.Background()
	resp, err := Client.Responses.New(ctx, responses.ResponseNewParams{
		Model:        ModelName,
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

func Vision(model, instructions, imageDataURL string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	resp, err := Client.Responses.New(ctx, responses.ResponseNewParams{
		Model:        model,
		Instructions: openai.String(instructions),
		Input: responses.ResponseNewParamsInputUnion{
			OfInputItemList: []responses.ResponseInputItemUnionParam{
				{
					OfMessage: &responses.EasyInputMessageParam{
						Role: responses.EasyInputMessageRoleUser,
						Content: responses.EasyInputMessageContentUnionParam{
							OfInputItemContentList: responses.ResponseInputMessageContentListParam{
								{
									OfInputImage: &responses.ResponseInputImageParam{
										ImageURL: openai.String(imageDataURL),
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		return "", err
	}
	return resp.OutputText(), nil
}

type ToolRunner func(name, argsJSON string) string

func Respond(history *[]responses.ResponseInputItemUnionParam, instructions string, defs []responses.ToolUnionParam, runner ToolRunner, maxRounds int) (string, error) {
	ctx := context.Background()
	for rounds := 0; rounds < maxRounds; rounds++ {
		resp, err := Client.Responses.New(ctx, responses.ResponseNewParams{
			Model:        ModelName,
			Instructions: openai.String(instructions),
			Tools:        defs,
			Input: responses.ResponseNewParamsInputUnion{
				OfInputItemList: *history,
			},
		})
		if err != nil {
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
			result := runner(c.Name, c.Arguments)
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
	return "", fmt.Errorf("tool round limit exceeded")
}

func ToolLoop(instructions, input string, defs []responses.ToolUnionParam, runner ToolRunner, maxRounds int) (string, error) {
	items := []responses.ResponseInputItemUnionParam{
		responses.ResponseInputItemParamOfMessage(input, responses.EasyInputMessageRoleUser),
	}
	return Respond(&items, instructions, defs, runner, maxRounds)
}
