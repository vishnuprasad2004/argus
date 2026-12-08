package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vishnuprasad2004/argus/agents"
	"github.com/vishnuprasad2004/argus/internal/tui/components"
)

func TestAIRequestStateAllowsOneActiveAndSequentialRequests(t *testing.T) {
	var state AIRequestState
	first, firstCtx, ok := state.Begin(context.Background())
	if !ok {
		t.Fatal("first request did not start")
	}
	if _, _, ok := state.Begin(context.Background()); ok {
		t.Fatal("second concurrent request started")
	}
	if !state.Finish(first) {
		t.Fatal("first request did not finish")
	}
	second, _, ok := state.Begin(context.Background())
	if !ok || second <= first {
		t.Fatalf("request ids did not increase: %d then %d", first, second)
	}
	if firstCtx.Err() == nil {
		t.Fatal("finishing request did not cancel its context")
	}
}

func TestAIRequestIDsDoNotCollideAcrossScreenLifetimes(t *testing.T) {
	var previous, current AIRequestState
	old, _, _ := previous.Begin(context.Background())
	previous.Finish(old)
	newID, _, _ := current.Begin(context.Background())
	if newID == old || current.Accepts(old) {
		t.Fatalf("new screen reused stale id %d", old)
	}
}

func TestAIRequestCompletionIsSingleAndPreservesPartial(t *testing.T) {
	var state AIRequestState
	id, _, _ := state.Begin(context.Background())
	query := components.NewQueryBar()
	query.Disable()
	thinking := components.NewThinkingIndicator()
	streaming := "some partial"
	answers := []string{"◆ Argus\nsome partial"}
	refreshes := 0
	msg := AIRequestCompletionMsg{RequestID: id, Outcome: AIRequestCanceled, Result: streaming, Err: context.Canceled}
	refresh := func() { refreshes++ }
	if !HandleAIRequestCompletion(&state, msg, &streaming, &answers, 80, &query, &thinking, refresh) {
		t.Fatal("completion rejected")
	}
	if HandleAIRequestCompletion(&state, msg, &streaming, &answers, 80, &query, &thinking, refresh) {
		t.Fatal("duplicate completion accepted")
	}
	if query.IsFocused() == false {
		t.Fatal("query input was not restored")
	}
	if streaming != "" || len(answers) != 2 || !strings.Contains(answers[0], "some") || !strings.Contains(answers[0], "partial") || !strings.Contains(answers[1], "partial response preserved") || refreshes != 1 {
		t.Fatalf("unexpected terminal state: stream=%q answers=%q refreshes=%d", streaming, answers, refreshes)
	}
}

func TestMemoryCommandResultUsesAuthoritativeCompletion(t *testing.T) {
	var state AIRequestState
	id, _, _ := state.Begin(context.Background())
	query := components.NewQueryBar()
	query.Disable()
	answers := []string{}
	streaming := ""
	if !HandleAIRequestCompletion(&state, AIRequestCompletionMsg{RequestID:id, Outcome:AIRequestCompleted, Result:"Memory not available"}, &streaming, &answers, 76, &query, new(components.ThinkingIndicator), func(){}) {
		t.Fatal("memory command completion rejected")
	}
	if len(answers)!=1 || !strings.Contains(answers[0],"Memory") || !query.IsFocused() { t.Fatalf("memory result was not shown once: %q",answers) }
}

func TestAIRequestIgnoresStaleCompletion(t *testing.T) {
	var state AIRequestState
	first, _, _ := state.Begin(context.Background())
	state.Finish(first)
	second, _, _ := state.Begin(context.Background())
	query := components.NewQueryBar()
	query.Disable()
	answers := []string{}
	accepted := HandleAIRequestCompletion(&state, AIRequestCompletionMsg{RequestID: first, Outcome: AIRequestCompleted, Result: "old"}, new(string), &answers, 80, &query, new(components.ThinkingIndicator), func() {})
	if accepted || state.ActiveID() != second || len(answers) != 0 || query.IsFocused() {
		t.Fatal("stale completion modified the active request")
	}
}

func TestAIRequestCancelDoesNotFinishUntilTerminalMessage(t *testing.T) {
	var state AIRequestState
	id, ctx, _ := state.Begin(context.Background())
	if !state.Cancel() || ctx.Err() != context.Canceled {
		t.Fatal("request cancellation did not reach its context")
	}
	if state.ActiveID() != id {
		t.Fatal("cancel action cleared request before its authoritative terminal message")
	}
}

func TestEventWatcherCancellationReleasesBlockedReceive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	o := &agents.Orchestrator{Events: make(chan agents.AgentEvent)}
	cmd := WatchAIRequestEvents(o, 1, ctx)
	done := make(chan any, 1)
	go func() { done <- cmd() }()
	cancel()
	select {
	case msg := <-done:
		if msg != nil {
			t.Fatalf("canceled watcher returned %T", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("event watcher remained blocked")
	}
}

func TestMissingConfigurationReturnsTerminalFailure(t *testing.T) {
	var state AIRequestState
	_, _, cmd, ok := state.Start(context.Background(), nil, "question", nil)
	if !ok {
		t.Fatal("request was not started")
	}
	msg, ok := cmd().(AIRequestCompletionMsg)
	if !ok || msg.Outcome != AIRequestFailed || msg.Err == nil || !strings.Contains(msg.Err.Error(), "AI not configured") {
		t.Fatalf("completion: %#v", msg)
	}
}

func TestCoreDropsStaleRequestEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core := NewCore(ctx, cancel, nil)
	core.Orch = &agents.Orchestrator{Events: make(chan agents.AgentEvent, 1)}
	old, _, _ := core.AIRequests.Begin(ctx)
	core.AIRequests.Finish(old)
	current, _, _ := core.AIRequests.Begin(ctx)
	cmd := core.HandleAgentEvent(components.AgentEventMsg{Type: agents.EventChunk, RequestID: old, Message: "stale"})
	if cmd == nil || core.StreamingAnswer != "" || core.AIRequests.ActiveID() != current {
		t.Fatal("stale event changed current request state")
	}
}
