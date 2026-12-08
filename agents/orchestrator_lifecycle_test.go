package agents

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vishnuprasad2004/argus/internal/config"
	"github.com/vishnuprasad2004/argus/internal/types"
)

type modelStep struct {
	chunks        []string
	err           error
	waitForCancel bool
	chunkSent     chan<- struct{}
}
type fakeStreamer struct {
	steps   []modelStep
	calls   int
	started chan struct{}
}

// fakeStreamer implements the narrow model seam without contacting a provider.
func (f *fakeStreamer) ChatStream(ctx context.Context, system string, history []ConversationTurn, user string, onChunk func(string)) (string, error) {
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.calls >= len(f.steps) {
		return "", errors.New("unexpected model call")
	}
	step := f.steps[f.calls]
	f.calls++
	var full strings.Builder
	for _, chunk := range step.chunks {
		if err := ctx.Err(); err != nil {
			return full.String(), err
		}
		full.WriteString(chunk)
		onChunk(chunk)
	}
	if step.chunkSent != nil {
		step.chunkSent <- struct{}{}
	}
	if step.waitForCancel {
		<-ctx.Done()
		return full.String(), ctx.Err()
	}
	return full.String(), step.err
}

func newTestOrchestrator(client ChatStreamer) *Orchestrator {
	return &Orchestrator{client: client, Events: make(chan AgentEvent, 32), statsAgent: &StatsAgent{}}
}

func collectEvents(ch <-chan AgentEvent) []AgentEvent {
	var events []AgentEvent
	for len(ch) > 0 {
		events = append(events, <-ch)
	}
	return events
}

func TestRunRequestSuccessfulStreamAndRequestIdentity(t *testing.T) {
	model := &fakeStreamer{steps: []modelStep{{chunks: []string{"hello ", "world"}}}}
	o := newTestOrchestrator(model)
	result, err := o.RunRequest(context.Background(), 41, "hello", nil)
	if err != nil || result != "hello world" {
		t.Fatalf("result=%q err=%v", result, err)
	}
	events := collectEvents(o.Events)
	if len(events) != 1 || events[0].Type != EventChunk || events[0].RequestID != 41 || events[0].Message != result {
		t.Fatalf("events: %+v", events)
	}
}

func TestRunRequestToolAssistedCompletion(t *testing.T) {
	model := &fakeStreamer{steps: []modelStep{{chunks: []string{"TOOL: stats\nREASON: count"}}, {chunks: []string{"two errors"}}}}
	o := newTestOrchestrator(model)
	result, err := o.RunRequest(context.Background(), 7, "count errors", []types.LogEntry{{Level: "ERROR"}})
	if err != nil || result != "two errors" {
		t.Fatalf("result=%q err=%v", result, err)
	}
	events := collectEvents(o.Events)
	if len(events) < 3 || events[0].RequestID != 7 || events[0].Type != EventToolCall {
		t.Fatalf("tool events: %+v", events)
	}
	for _, event := range events {
		if event.Type == EventAnswer {
			t.Fatal("terminal completion was duplicated as an event")
		}
	}
}

func TestRunRequestProviderErrorFallsBackToStats(t *testing.T) {
	o := newTestOrchestrator(&fakeStreamer{steps: []modelStep{{err: errors.New("provider unavailable")}}})
	result, err := o.RunRequest(context.Background(), 3, "summarize", []types.LogEntry{{Level: "ERROR"}})
	if err != nil || !strings.Contains(result, "Total: 1 lines") || !strings.Contains(result, "AI analysis unavailable") {
		t.Fatalf("fallback result=%q err=%v", result, err)
	}
	events := collectEvents(o.Events)
	if len(events) != 1 || events[0].Type != EventWarning || events[0].RequestID != 3 {
		t.Fatalf("fallback events: %+v", events)
	}
}

func TestRunRequestProviderErrorPreservesPartialAsFailure(t *testing.T) {
	providerErr := errors.New("stream interrupted")
	o := newTestOrchestrator(&fakeStreamer{steps: []modelStep{{chunks: []string{"partial answer"}, err: providerErr}}})
	result, err := o.RunRequest(context.Background(), 8, "question", nil)
	if result != "partial answer" || !errors.Is(err, providerErr) {
		t.Fatalf("result=%q err=%v", result, err)
	}
	events := collectEvents(o.Events)
	if len(events) != 1 || events[0].Type != EventChunk {
		t.Fatalf("partial events: %+v", events)
	}
}

func TestRunRequestCancellationDuringStreamingKeepsPartial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	chunkSent := make(chan struct{}, 1)
	model := &fakeStreamer{steps: []modelStep{{chunks: []string{"partial"}, waitForCancel: true, chunkSent: chunkSent}}}
	o := newTestOrchestrator(model)
	done := make(chan struct {
		result string
		err    error
	}, 1)
	go func() {
		result, err := o.RunRequest(ctx, 22, "question", nil)
		done <- struct {
			result string
			err    error
		}{result, err}
	}()
	select {
	case <-chunkSent:
	case <-time.After(time.Second):
		t.Fatal("fake model did not stream the partial response")
	}
	cancel()
	select {
	case got := <-done:
		if got.result != "partial" || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("result=%q err=%v", got.result, got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled stream did not return")
	}
}

func TestRunRequestMissingConfigurationAndMemoryResponse(t *testing.T) {
	o := newTestOrchestrator(nil)
	if _, err := o.RunRequest(context.Background(), 1, "explain", nil); err == nil || !strings.Contains(err.Error(), "AI not configured") {
		t.Fatalf("missing config error=%v", err)
	}
	result, err := o.RunRequest(context.Background(), 2, "remember that local tests do not call providers", nil)
	if err != nil || !strings.Contains(result, "Memory not available") {
		t.Fatalf("memory result=%q err=%v", result, err)
	}
	if len(o.Events) != 0 {
		t.Fatal("memory result emitted a second terminal event")
	}
}

func TestAgentConstructorsRejectMissingConfiguration(t *testing.T) {
	for _, create := range []func(*config.Config) (*GeminiClient, error){CreateAgent, CreateAgentWithConfig} {
		if _, err := create(nil); err == nil { t.Fatal("nil config did not return an error") }
		if _, err := create(&config.Config{}); err == nil { t.Fatal("empty API key did not return an error") }
	}
}

func TestRunRequestCancellationUnblocksFullEventChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	model := &fakeStreamer{steps: []modelStep{{chunks: []string{strings.Repeat("x", 100)}}}, started: started}
	o := newTestOrchestrator(model)
	for i := 0; i < cap(o.Events); i++ {
		o.Events <- AgentEvent{Message: "full"}
	}
	done := make(chan error, 1)
	go func() { _, err := o.RunRequest(ctx, 9, "question", nil); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("model was not entered")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("event producer remained blocked")
	}
}
