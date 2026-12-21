package agents

import (
	"context"
	"fmt"
	"strings"

	"github.com/vishnuprasad2004/argus/internal/config"
	"google.golang.org/genai"
)

// Client wraps the official Google Gemini SDK
// replaces the LangChainGo googleai.GoogleAI
type GeminiClient struct {
	client *genai.Client
	model  string
}

func CreateAgent(cfg *config.Config) (*GeminiClient, error) {
	if cfg == nil || strings.TrimSpace(cfg.GeminiAPIKey) == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY not set")
	}

	// Default fallback model if empty in config
	model := cfg.Model
	if model == "" {
		model = "gemini-2.5-flash"
	}

	apiKey := cfg.GeminiAPIKey
	if apiKey == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY not set")
	}

	ctx := context.Background()
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  apiKey,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create Gemini client: %w", err)
	}

	return &GeminiClient{
		client: client,
		model:  model, // fast, free tier, stable
	}, nil
}

// Generate is a simple single-turn call — used by sub-agents
func (g *GeminiClient) Generate(ctx context.Context, prompt string) (string, error) {

	if g == nil || g.client == nil {
		return "", fmt.Errorf("Gemini client is not initialized — check your GEMINI_API_KEY in ~/.argus/config.yaml")
	}

	result, err := g.client.Models.GenerateContent(ctx,
		g.model,
		genai.Text(prompt),
		nil,
	)
	if err != nil {
		return "", fmt.Errorf("generate: %w", err)
	}
	return result.Text(), nil
}

// GenerateTurn sends structured conversation parts and native declarations to Gemini.
func (g *GeminiClient) GenerateTurn(ctx context.Context, system string, history []*genai.Content, tools []*genai.Tool) (*genai.GenerateContentResponse, error) {
	if g == nil || g.client == nil {
		return nil, fmt.Errorf("Gemini client is not initialized — check your GEMINI_API_KEY in ~/.argus/config.yaml")
	}
	cfg := &genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{Parts: []*genai.Part{genai.NewPartFromText(system)}},
		Tools:             tools,
		ToolConfig:        &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{Mode: genai.FunctionCallingConfigModeAuto}},
	}
	result, err := g.client.Models.GenerateContent(ctx, g.model, history, cfg)
	if err != nil {
		return nil, fmt.Errorf("chat: %w", err)
	}
	return result, nil
}
func CreateAgentWithConfig(cfg *config.Config) (*GeminiClient, error) {
	if cfg == nil || strings.TrimSpace(cfg.GeminiAPIKey) == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY not set")
	}
	ctx := context.Background()
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  cfg.GeminiAPIKey,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, err
	}
	return &GeminiClient{
		client: client,
		model:  cfg.Model,
	}, nil
}
