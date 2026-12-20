package agents

import (
	"context"
	"fmt"
	"strings"

	"github.com/vishnuprasad2004/argus/internal/memory"
	"github.com/vishnuprasad2004/argus/internal/types"
	"github.com/vishnuprasad2004/argus/pipeline"
)

type Orchestrator struct {
	client     ChatStreamer
	logAgent   *LogAnalysisAgent
	rcaAgent   *RCAAgent
	statsAgent *StatsAgent
	Events     chan AgentEvent // TUI listens to this
	history    []ConversationTurn
	memory     *memory.Store // the procedural memory for providing more context
}

var SYSTEM_PROMPT = `
You are Argus, an expert SRE AI assistant embedded in a terminal tool.
You are having a conversation with a developer about their running service.

You have access to these tools (use them ONLY when the user's question requires it):
- log_analysis: reads and extracts patterns/errors from logs. Use when user asks about errors, failures, anomalies.
- stats: counts log levels, computes error rate. Use when user asks for numbers/metrics/counts.
- rca: identifies root cause from log analysis. Use when user asks WHY something failed.

Rules:
- If the user is just chatting ("ok thanks", "got it", "cool") — reply conversationally, NO tools.
- If the user asks a follow-up on your previous answer — answer from context, NO tools unless new info needed.
- Only call a tool if the answer genuinely requires reading the logs.
- Use clear Markdown that reads well in a terminal. Keep explanations concise and use headings or lists when they improve readability.
- When providing code, put it in fenced Markdown blocks labeled with the correct language (such as go or bash). Preserve indentation and line breaks; never put code in a table or flatten it into prose.
- For multi-file examples, label each code block with its file path. Provide complete, directly usable examples when practical; mark partial snippets clearly and do not replace important code with unexplained ellipses.
- Separate a short explanation from the code. Put commands in their own fenced bash block.
- You remember the full conversation below.

When you need a tool, reply EXACTLY in this format and nothing else:
TOOL: tool_name
REASON: why you need it

Otherwise just reply normally.
`

func NewOrchestrator(client ChatStreamer) *Orchestrator {
	store, _ := memory.NewStore()
	var gemini *GeminiClient
	if concrete, ok := client.(*GeminiClient); ok {
		gemini = concrete
		if gemini == nil {
			client = nil
		}
	}
	return &Orchestrator{
		client: client,
		logAgent: func() *LogAnalysisAgent {
			if gemini == nil {
				return nil
			}
			return &LogAnalysisAgent{client: gemini}
		}(),
		rcaAgent: func() *RCAAgent {
			if gemini == nil {
				return nil
			}
			return &RCAAgent{client: gemini}
		}(),
		statsAgent: &StatsAgent{}, // no LLM needed
		Events:     make(chan AgentEvent, 10),
		memory:     store,
	}
}

func (o *Orchestrator) Run(ctx context.Context, query string, logs []types.LogEntry, sourceNames ...string) (string, error) {
	return o.RunRequest(ctx, 0, query, logs, sourceNames...)
}

// RunRequest emits only nonterminal events. Its return value is the single terminal result.
func (o *Orchestrator) RunRequest(ctx context.Context, requestID uint64, query string, logs []types.LogEntry, sourceNames ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	// check for remember command first
	if isRemember, section, fact := parseRememberCommand(query); isRemember {
		return o.handleRemember(section, fact)
	}
	if o.client == nil {
		return "", fmt.Errorf("AI not configured — add GEMINI_API_KEY to ~/.argus/config.yaml")
	}
	o.history = append(o.history, ConversationTurn{
		Role:    "user",
		Content: query,
	})

	var historyStr strings.Builder
	for _, turn := range o.history {
		fmt.Fprintf(&historyStr, "%s: %s\n", turn.Role, turn.Content)
	}

	logs = pipeline.Scrub(logs)

	logContext := ""
	if len(logs) > 0 {
		logContext = fmt.Sprintf("\n\nAvailable log data: %d entries, last entry at %s",
			len(logs), logs[len(logs)-1].Timestamp.Format("15:04:05"))
	}

	systemPrompt := o.buildSystemPrompt(query, sourceNames)
	userMsg := fmt.Sprintf("%s\n\n%s", query, logContext)

	// ── single streaming call ─────────────────────────────────────────
	// stream everything — check if first line is a tool call
	var full strings.Builder
	_, err := o.client.ChatStream(ctx, systemPrompt,
		o.history[:len(o.history)-1], userMsg,
		func(chunk string) {
			full.WriteString(chunk)
		},
	)
	if err != nil {
		if full.Len() > 0 {
			if emitErr := o.emitChunks(ctx, requestID, full.String()); emitErr != nil {
				return full.String(), emitErr
			}
			return full.String(), err
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return o.fallbackToStats(ctx, requestID, logs, err)
	}

	response := strings.TrimSpace(full.String())

	// ── tool call or direct answer ────────────────────────────────────
	if strings.HasPrefix(response, "TOOL:") {
		// was a tool call — handle it (will stream the synthesis)
		return o.handleToolCall(ctx, requestID, response, query, logs, historyStr.String())
	}

	// ── direct answer — fire chunks to TUI now ────────────────────────
	// split into small chunks so TUI renders progressively
	if err := o.emitChunks(ctx, requestID, response); err != nil {
		return response, err
	}

	o.history = append(o.history, ConversationTurn{Role: "assistant", Content: response})
	return response, nil
}

func (o *Orchestrator) emit(ctx context.Context, requestID uint64, event AgentEvent) error {
	event.RequestID = requestID
	select {
	case o.Events <- event:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (o *Orchestrator) emitChunks(ctx context.Context, requestID uint64, response string) error {
	runes := []rune(response)
	for i := 0; i < len(runes); i += 50 {
		end := min(i+50, len(runes))
		if err := o.emit(ctx, requestID, AgentEvent{Type: EventChunk, Tool: "orchestrator", Message: string(runes[i:end])}); err != nil {
			return err
		}
	}
	return nil
}

func (o *Orchestrator) buildSystemPrompt(query string, sourceNames []string) string {
	base := `You are Argus, an expert SRE AI assistant in a terminal tool.
You have access to these tools (use ONLY when genuinely needed):
- log_analysis: extracts errors and patterns from logs
- stats: counts log levels and error rate (zero cost)  
- rca: identifies root cause from log analysis

Rules:
- Casual replies → respond conversationally, NO tools
- Follow-up questions → answer from context, NO tools unless needed
- Only call a tool if the answer requires reading logs
- Use clear, concise Markdown that reads well in a terminal.
- When providing code, use fenced code blocks with the correct language identifier, preserve indentation, and label blocks with file paths when showing multiple files. Never flatten code into prose or a table.
- Give a short explanation separately from the code; do not omit important code with unexplained ellipses.

When you need a tool, reply EXACTLY:
TOOL: tool_name
REASON: why

Otherwise reply normally.`

	// inject memory context if available
	if o.memory != nil {
		memCtx, err := o.memory.Build(query, sourceNames)
		if err == nil {
			base += memCtx.ToPromptString()
		}
	}

	return base
}

func (o *Orchestrator) handleToolCall(ctx context.Context, requestID uint64, toolResponse, originalQuery string, logs []types.LogEntry, historyStr string) (string, error) {

	// parse which tool orch asked for
	// response looks like: "TOOL: log_analysis\nREASON: user asking about errors"
	lines := strings.Split(strings.TrimSpace(toolResponse), "\n")
	toolName := strings.TrimPrefix(lines[0], "TOOL:")
	toolName = strings.TrimSpace(toolName)

	if err := o.emit(ctx, requestID, AgentEvent{Type: EventToolCall, Tool: toolName, Message: "running..."}); err != nil {
		return "", err
	}

	// run the tool
	var toolResult string
	var err error

	switch toolName {
	case "log_analysis":
		if o.logAgent == nil {
			return "", fmt.Errorf("log analysis unavailable: AI not configured")
		}
		out, e := o.logAgent.Run(ctx, AgentInput{Logs: logs, Query: originalQuery})
		toolResult, err = out.Result, e

	case "stats":
		out, e := o.statsAgent.Run(ctx, AgentInput{Logs: logs})
		toolResult, err = out.Result, e

	case "rca":
		if o.logAgent == nil || o.rcaAgent == nil {
			return "", fmt.Errorf("root cause analysis unavailable: AI not configured")
		}
		// rca needs log analysis first
		logOut, e := o.logAgent.Run(ctx, AgentInput{Logs: logs, Query: originalQuery})
		if e != nil {
			return "", e
		}
		out, e := o.rcaAgent.Run(ctx, AgentInput{Query: originalQuery, Context: logOut.Result})
		toolResult, err = out.Result, e

	default:
		toolResult = "unknown tool"
	}

	if err != nil {
		return "", fmt.Errorf("tool %s: %w", toolName, err)
	}

	if err := o.emit(ctx, requestID, AgentEvent{Type: EventToolCall, Tool: toolName, Message: "done"}); err != nil {
		return "", err
	}

	// feed tool result BACK to orchestrator so IT writes the final answer
	// this is key — tool result is not shown raw, orch synthesizes it
	finalPrompt := fmt.Sprintf(`
		You are Argus, an SRE AI assistant. 

		Conversation so far:
		%s

		You just ran the %s tool and got this result:
		%s

		Now answer the user's question: "%s"

		Be conversational and concise. No markdown. No preamble like "Based on the tool results".
		Just answer naturally as if you already knew this.
		`, historyStr, toolName, toolResult, originalQuery)

	var full strings.Builder
	var emitErr error
	_, err = o.client.ChatStream(ctx, SYSTEM_PROMPT,
		o.history[:len(o.history)-1], finalPrompt,
		func(chunk string) {
			full.WriteString(chunk)
			if emitErr == nil {
				emitErr = o.emit(ctx, requestID, AgentEvent{
					Type:    EventChunk,
					Tool:    "orchestrator",
					Message: chunk,
				})
			}
		},
	)
	if emitErr != nil {
		return full.String(), emitErr
	}
	if err != nil {
		return full.String(), err
	}

	final := full.String()
	o.history = append(o.history, ConversationTurn{Role: "assistant", Content: final})
	return final, nil
}

// RunStats runs just the stats agent — no LLM, instant response
// exported so main.go and TUI can call it directly for /stats preset
func (o *Orchestrator) RunStats(ctx context.Context, logs []types.LogEntry) (AgentOutput, error) {
	return o.statsAgent.Run(ctx, AgentInput{Logs: logs})
}

func (o *Orchestrator) fallbackToStats(ctx context.Context, requestID uint64, logs []types.LogEntry, originalErr error) (string, error) {
	if err := o.emit(ctx, requestID, AgentEvent{
		Type:    EventWarning,
		Message: "AI unavailable — showing stats only",
	}); err != nil {
		return "", err
	}
	out, err := o.statsAgent.Run(ctx, AgentInput{Logs: logs})
	if err != nil {
		return "", originalErr // both failed, return original error
	}
	fallback := out.Result + "\n\n⚠ AI analysis unavailable"
	o.history = append(o.history, ConversationTurn{Role: "assistant", Content: fallback})
	return fallback, nil
}

// parseRememberCommand detects "remember that..." queries
// returns section and fact to store
func parseRememberCommand(query string) (bool, string, string) {
	lower := strings.ToLower(strings.TrimSpace(query))

	prefixes := []string{
		"remember that ",
		"remember ",
		"note that ",
		"keep in mind ",
		"don't forget that ",
	}

	for _, prefix := range prefixes {
		if strings.HasPrefix(lower, prefix) {
			fact := query[len(prefix):]

			// guess section from content
			section := guessSection(fact)
			return true, section, fact
		}
	}
	return false, "", ""
}

// guessSection picks the right agent.md section for a fact
func guessSection(fact string) string {
	lower := strings.ToLower(fact)
	switch {
	case strings.ContainsAny(lower, "port runs service api"):
		return "Known Services"
	case strings.Contains(lower, "prefer") ||
		strings.Contains(lower, "always") ||
		strings.Contains(lower, "never"):
		return "Preferences"
	case strings.Contains(lower, "team") ||
		strings.Contains(lower, "prod") ||
		strings.Contains(lower, "cloud"):
		return "Team Context"
	default:
		return "My Stack"
	}
}

// handleRemember stores the fact and responds conversationally
func (o *Orchestrator) handleRemember(section, fact string) (string, error) {
	if o.memory == nil {
		return "Memory not available — check ~/.argus/ directory", nil
	}

	if err := o.memory.AppendAgent(section, fact); err != nil {
		return "", fmt.Errorf("remember: %w", err)
	}

	return fmt.Sprintf("Got it. I've noted that under **%s** in your agent memory.\nI'll use this in future sessions.", section), nil
}
