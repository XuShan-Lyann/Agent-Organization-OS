// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	openai "github.com/sashabaranov/go-openai"
)

type tokenUsage struct {
	prompt     int
	completion int
}

type modelConnector struct {
	provider    string
	protocol    string
	model       string
	endpoint    string
	inputPrice  float64
	outputPrice float64
	priced      bool
	run         func(context.Context, string) (string, tokenUsage, error)
}

func (c *modelConnector) Provider() string { return c.provider }
func (c *modelConnector) Protocol() string { return c.protocol }
func (c *modelConnector) Model() string    { return c.model }
func (c *modelConnector) Endpoint() string { return c.endpoint }

func (c *modelConnector) Pricing() (float64, float64, bool) {
	return c.inputPrice, c.outputPrice, c.priced
}

func (c *modelConnector) Query(ctx context.Context, prompt string) (string, tokenUsage, error) {
	return c.run(ctx, prompt)
}

func loopbackConnectors(serverURL string, timeout time.Duration) ([]*modelConnector, error) {
	var connectors []*modelConnector
	openAIConnector, err := newOpenAIConnector("openai", "loopback-openai", serverURL, loopbackAPIKey, timeout, 0, 0, false)
	if err != nil {
		return nil, err
	}
	connectors = append(connectors, openAIConnector)

	anthropicConnector, err := newAnthropicConnector("anthropic", "loopback-anthropic", serverURL, loopbackAPIKey, timeout, 0, 0, false)
	if err != nil {
		return nil, err
	}
	connectors = append(connectors, anthropicConnector)

	bedrockConnector, err := newBedrockConnector("bedrock", "loopback-bedrock", "us-east-1", serverURL, timeout, 0, 0, false, true)
	if err != nil {
		return nil, err
	}
	connectors = append(connectors, bedrockConnector)
	return connectors, nil
}

func liveConnectors(names []string) ([]*modelConnector, error) {
	connectors := make([]*modelConnector, 0, len(names))
	for _, name := range names {
		switch name {
		case "openai":
			model := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_OPENAI_MODEL"))
			key := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_OPENAI_API_KEY"))
			if key == "" {
				key = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
			}
			endpoint := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_OPENAI_BASE_URL"))
			if endpoint == "" {
				endpoint = "https://api.openai.com/v1"
			}
			if model == "" || key == "" {
				return nil, fmt.Errorf("openai live mode requires OPENAGENT_BENCH_OPENAI_MODEL and OPENAGENT_BENCH_OPENAI_API_KEY (or OPENAI_API_KEY)")
			}
			input, output, priced, err := pricesFromEnv("OPENAGENT_BENCH_OPENAI")
			if err != nil {
				return nil, err
			}
			connector, err := newOpenAIConnector(name, model, endpoint, key, 60*time.Second, input, output, priced)
			if err != nil {
				return nil, err
			}
			connectors = append(connectors, connector)
		case "anthropic":
			model := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_ANTHROPIC_MODEL"))
			key := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_ANTHROPIC_API_KEY"))
			if key == "" {
				key = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
			}
			endpoint := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_ANTHROPIC_BASE_URL"))
			if endpoint == "" {
				endpoint = "https://api.anthropic.com"
			}
			if model == "" || key == "" {
				return nil, fmt.Errorf("anthropic live mode requires OPENAGENT_BENCH_ANTHROPIC_MODEL and OPENAGENT_BENCH_ANTHROPIC_API_KEY (or ANTHROPIC_API_KEY)")
			}
			input, output, priced, err := pricesFromEnv("OPENAGENT_BENCH_ANTHROPIC")
			if err != nil {
				return nil, err
			}
			connector, err := newAnthropicConnector(name, model, endpoint, key, 60*time.Second, input, output, priced)
			if err != nil {
				return nil, err
			}
			connectors = append(connectors, connector)
		case "bedrock":
			model := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_BEDROCK_MODEL"))
			region := strings.TrimSpace(os.Getenv("OPENAGENT_BENCH_BEDROCK_REGION"))
			if region == "" {
				region = "us-east-1"
			}
			if model == "" {
				return nil, fmt.Errorf("bedrock live mode requires OPENAGENT_BENCH_BEDROCK_MODEL")
			}
			input, output, priced, err := pricesFromEnv("OPENAGENT_BENCH_BEDROCK")
			if err != nil {
				return nil, err
			}
			connector, err := newBedrockConnector(name, model, region, "", 60*time.Second, input, output, priced, false)
			if err != nil {
				return nil, err
			}
			connectors = append(connectors, connector)
		default:
			return nil, fmt.Errorf("unknown provider %q", name)
		}
	}
	return connectors, nil
}

func newOpenAIConnector(provider, model, endpoint, key string, timeout time.Duration, inputPrice, outputPrice float64, priced bool) (*modelConnector, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("openai model is empty")
	}
	if strings.TrimSpace(endpoint) == "" {
		return nil, fmt.Errorf("openai endpoint is empty")
	}
	cfg := openai.DefaultConfig(key)
	cfg.BaseURL = endpoint
	cfg.HTTPClient = &http.Client{Timeout: timeout}
	client := openai.NewClientWithConfig(cfg)
	return &modelConnector{
		provider:    provider,
		protocol:    "OpenAI Chat Completions",
		model:       model,
		endpoint:    endpointHost(endpoint),
		inputPrice:  inputPrice,
		outputPrice: outputPrice,
		priced:      priced,
		run: func(ctx context.Context, prompt string) (string, tokenUsage, error) {
			response, err := client.CreateChatCompletion(ctx, openai.ChatCompletionRequest{
				Model: model,
				Messages: []openai.ChatCompletionMessage{{
					Role:    openai.ChatMessageRoleUser,
					Content: prompt,
				}},
			})
			if err != nil {
				return "", tokenUsage{}, err
			}
			if len(response.Choices) == 0 {
				return "", tokenUsage{}, fmt.Errorf("openai: response contains no choices")
			}
			return response.Choices[0].Message.Content, tokenUsage{
				prompt:     response.Usage.PromptTokens,
				completion: response.Usage.CompletionTokens,
			}, nil
		},
	}, nil
}

func newAnthropicConnector(provider, model, endpoint, key string, timeout time.Duration, inputPrice, outputPrice float64, priced bool) (*modelConnector, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("anthropic model is empty")
	}
	if strings.TrimSpace(endpoint) == "" {
		return nil, fmt.Errorf("anthropic endpoint is empty")
	}
	client := anthropic.NewClient(
		option.WithAPIKey(key),
		option.WithBaseURL(endpoint),
		option.WithHTTPClient(&http.Client{Timeout: timeout}),
	)
	return &modelConnector{
		provider:    provider,
		protocol:    "Anthropic Messages",
		model:       model,
		endpoint:    endpointHost(endpoint),
		inputPrice:  inputPrice,
		outputPrice: outputPrice,
		priced:      priced,
		run: func(ctx context.Context, prompt string) (string, tokenUsage, error) {
			response, err := client.Messages.New(ctx, anthropic.MessageNewParams{
				Model:     anthropic.Model(model),
				MaxTokens: 64,
				Messages: []anthropic.MessageParam{
					anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
				},
			})
			if err != nil {
				return "", tokenUsage{}, err
			}
			var parts []string
			for _, block := range response.Content {
				if block.Type == "text" && block.Text != "" {
					parts = append(parts, block.Text)
				}
			}
			return strings.Join(parts, ""), tokenUsage{
				prompt:     int(response.Usage.InputTokens),
				completion: int(response.Usage.OutputTokens),
			}, nil
		},
	}, nil
}

func newBedrockConnector(provider, model, region, endpoint string, timeout time.Duration, inputPrice, outputPrice float64, priced, loopback bool) (*modelConnector, error) {
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("bedrock model is empty")
	}
	if strings.TrimSpace(region) == "" {
		return nil, fmt.Errorf("bedrock region is empty")
	}
	options := []func(*config.LoadOptions) error{
		config.WithRegion(region),
		config.WithHTTPClient(&http.Client{Timeout: timeout}),
	}
	if loopback {
		options = append(options, config.WithCredentialsProvider(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "benchmark", SecretAccessKey: "benchmark"}, nil
		})))
	}
	cfg, err := config.LoadDefaultConfig(context.Background(), options...)
	if err != nil {
		return nil, fmt.Errorf("load bedrock config: %w", err)
	}
	client := bedrockruntime.NewFromConfig(cfg, func(options *bedrockruntime.Options) {
		if strings.TrimSpace(endpoint) != "" {
			options.BaseEndpoint = aws.String(endpoint)
		}
	})
	displayEndpoint := endpointHost(endpoint)
	if displayEndpoint == "" {
		displayEndpoint = "bedrock." + region + ".amazonaws.com"
	}
	return &modelConnector{
		provider:    provider,
		protocol:    "AWS Bedrock Converse",
		model:       model,
		endpoint:    displayEndpoint,
		inputPrice:  inputPrice,
		outputPrice: outputPrice,
		priced:      priced,
		run: func(ctx context.Context, prompt string) (string, tokenUsage, error) {
			response, err := client.Converse(ctx, &bedrockruntime.ConverseInput{
				ModelId: aws.String(model),
				Messages: []types.Message{{
					Role: types.ConversationRoleUser,
					Content: []types.ContentBlock{
						&types.ContentBlockMemberText{Value: prompt},
					},
				}},
				InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(64)},
			})
			if err != nil {
				return "", tokenUsage{}, err
			}
			message, ok := response.Output.(*types.ConverseOutputMemberMessage)
			if !ok {
				return "", tokenUsage{}, fmt.Errorf("bedrock: unexpected output type %T", response.Output)
			}
			var parts []string
			for _, block := range message.Value.Content {
				if text, ok := block.(*types.ContentBlockMemberText); ok && text.Value != "" {
					parts = append(parts, text.Value)
				}
			}
			usage := tokenUsage{}
			if response.Usage != nil {
				if response.Usage.InputTokens != nil {
					usage.prompt = int(*response.Usage.InputTokens)
				}
				if response.Usage.OutputTokens != nil {
					usage.completion = int(*response.Usage.OutputTokens)
				}
			}
			return strings.Join(parts, ""), usage, nil
		},
	}, nil
}

func pricesFromEnv(prefix string) (float64, float64, bool, error) {
	inputRaw := strings.TrimSpace(os.Getenv(prefix + "_INPUT_USD_PER_MTOK"))
	outputRaw := strings.TrimSpace(os.Getenv(prefix + "_OUTPUT_USD_PER_MTOK"))
	if inputRaw == "" && outputRaw == "" {
		return 0, 0, false, nil
	}
	if inputRaw == "" || outputRaw == "" {
		return 0, 0, false, fmt.Errorf("%s_INPUT_USD_PER_MTOK and %s_OUTPUT_USD_PER_MTOK must be set together", prefix, prefix)
	}
	input, err := parsePrice(inputRaw)
	if err != nil {
		return 0, 0, false, fmt.Errorf("%s_INPUT_USD_PER_MTOK: %w", prefix, err)
	}
	output, err := parsePrice(outputRaw)
	if err != nil {
		return 0, 0, false, fmt.Errorf("%s_OUTPUT_USD_PER_MTOK: %w", prefix, err)
	}
	return input, output, true, nil
}

func parsePrice(raw string) (float64, error) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, err
	}
	if value < 0 {
		return 0, errors.New("price cannot be negative")
	}
	return value, nil
}

func endpointHost(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return strings.TrimSpace(raw)
}
