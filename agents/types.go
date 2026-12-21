package agents

import (
	"context"

	"github.com/vishnuprasad2004/argus/internal/types"
	"google.golang.org/genai"
)

// ChatModel is the narrow Gemini request seam used by the orchestrator and tests.
// Keeping SDK content intact preserves function-call IDs and thought signatures.
type ChatModel interface {
	StreamTurn(context.Context, string, []*genai.Content, []*genai.Tool, func(string)) (*genai.GenerateContentResponse, error)
}

type AgentInput struct {
	Query   string
	Logs    []types.LogEntry
	Context string
}

type AgentOutput struct {
	Result     string
	Structured map[string]any
	TokensUsed int
}

type EventType string

const (
	EventThinking EventType = "thinking"
	EventToolCall EventType = "tool_call"
	EventAnswer   EventType = "answer"
	EventWarning  EventType = "warning"
	EventError    EventType = "error"
	EventChunk    EventType = "chunk"
)

type AgentEvent struct {
	RequestID  uint64
	Type       EventType
	Tool       string
	ToolCallID string
	ToolStatus ToolStatus
	Message    string
}

type ToolStatus string

const (
	ToolStarted   ToolStatus = "started"
	ToolCompleted ToolStatus = "completed"
	ToolFailed    ToolStatus = "failed"
	ToolCanceled  ToolStatus = "canceled"
)

type Agent interface {
	Name() string
	Description() string
	Run(ctx context.Context, input AgentInput) (AgentOutput, error)
}
