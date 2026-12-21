package agents

import (
	"context"
	"encoding/json"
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

var ErrIncompleteFunctionCall = fmt.Errorf("incomplete streamed function call; refusing to execute it")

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

// StreamTurn sends structured history and declarations, forwarding only visible
// text deltas while retaining the provider's structured model parts.
func (g *GeminiClient) StreamTurn(ctx context.Context, system string, history []*genai.Content, tools []*genai.Tool, onText func(string)) (*genai.GenerateContentResponse, error) {
	if g == nil || g.client == nil {
		return nil, fmt.Errorf("Gemini client is not initialized — check your GEMINI_API_KEY in ~/.argus/config.yaml")
	}
	cfg := &genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{Parts: []*genai.Part{genai.NewPartFromText(system)}},
		Tools:             tools,
		ToolConfig:        &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{Mode: genai.FunctionCallingConfigModeAuto}},
	}
	stream := g.client.Models.GenerateContentStream(ctx, g.model, history, cfg)
	assembled := &genai.GenerateContentResponse{}
	var candidate *genai.Candidate
	var content *genai.Content
	callKeys := make(map[string]bool)
	for result, err := range stream {
		if err != nil {
			if candidate != nil {
				candidate.Content = content
				assembled.Candidates = []*genai.Candidate{candidate}
			}
			return assembled, fmt.Errorf("chat stream: %w", err)
		}
		if result == nil || len(result.Candidates) == 0 || result.Candidates[0] == nil || result.Candidates[0].Content == nil {
			continue
		}
		chunk := result.Candidates[0]
		if candidate == nil {
			copyCandidate := *chunk
			candidate = &copyCandidate
			content = &genai.Content{Role: chunk.Content.Role}
		} else {
			candidate = cloneCandidateMetadata(chunk, candidate)
		}
		visible, mergeErr := appendStreamParts(content, chunk.Content, callKeys)
		if visible != "" && onText != nil {
			onText(visible)
		}
		if mergeErr != nil {
			candidate.Content = content
			assembled.Candidates = []*genai.Candidate{candidate}
			return assembled, mergeErr
		}
	}
	if candidate == nil {
		return assembled, nil
	}
	candidate.Content = content
	assembled.Candidates = []*genai.Candidate{candidate}
	return assembled, nil
}

func appendStreamParts(content, chunk *genai.Content, callKeys map[string]bool) (string, error) {
	var visible strings.Builder
	for _, part := range chunk.Parts {
		if part == nil {
			continue
		}
		if part.FunctionCall != nil {
			fc := part.FunctionCall
			if len(fc.PartialArgs) > 0 || (fc.WillContinue != nil && *fc.WillContinue) {
				return visible.String(), ErrIncompleteFunctionCall
			}
			keyBytes, _ := json.Marshal(struct {
				ID   string
				Name string
				Args map[string]any
			}{fc.ID, fc.Name, fc.Args})
			key := string(keyBytes)
			if callKeys[key] {
				continue
			}
			callKeys[key] = true
		}
		content.Parts = append(content.Parts, part)
		if part.Text != "" && !part.Thought {
			visible.WriteString(part.Text)
		}
	}
	return visible.String(), nil
}

func cloneCandidateMetadata(latest, previous *genai.Candidate) *genai.Candidate {
	copyCandidate := *latest
	if copyCandidate.Content == nil && previous != nil {
		copyCandidate.Content = previous.Content
	}
	return &copyCandidate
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
