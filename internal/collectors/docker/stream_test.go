package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vishnuprasad2004/argus/internal/types"
)

type testReadCloser struct {
	io.Reader
	closed chan struct{}
	once   sync.Once
}

func (r *testReadCloser) Close() error {
	r.once.Do(func() {
		close(r.closed)
		if br, ok := r.Reader.(*blockingReader); ok {
			close(br.unblocked)
		}
	})
	return nil
}

func dockerFrame(payload string) []byte {
	b := make([]byte, 8+len(payload))
	b[0] = 1
	binary.BigEndian.PutUint32(b[4:8], uint32(len(payload)))
	copy(b[8:], payload)
	return b
}

func TestReadDockerStreamNormalCompletion(t *testing.T) {
	r := &testReadCloser{Reader: bytes.NewReader(dockerFrame("line one\nline two\n")), closed: make(chan struct{})}
	var got []string
	err := readDockerStream(context.Background(), r, func(s string) error { got = append(got, s); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "line one" || got[1] != "line two" {
		t.Fatalf("unexpected lines: %#v", got)
	}
	select {
	case <-r.closed:
	default:
		t.Fatal("reader was not closed")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("source failed") }

func TestReadDockerStreamPropagatesCopyError(t *testing.T) {
	r := &testReadCloser{Reader: failingReader{}, closed: make(chan struct{})}
	err := readDockerStream(context.Background(), r, func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "source failed") {
		t.Fatalf("copy error not propagated: %v", err)
	}
}

func TestReadDockerStreamCancellationWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &testReadCloser{Reader: &blockingReader{started: make(chan struct{}), unblocked: make(chan struct{})}, closed: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- readDockerStream(ctx, r, func(string) error { return nil }) }()
	// The reader announces entry into Read without relying on a delay.
	<-r.Reader.(*blockingReader).started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not stop after cancellation")
	}
}

type blockingReader struct {
	started   chan struct{}
	unblocked chan struct{}
}

func (r *blockingReader) Read([]byte) (int, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	<-r.unblocked
	return 0, io.EOF
}

func TestSendLogCancellationWhenChannelFull(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan types.LogEntry, 1)
	ch <- types.LogEntry{Message: "occupied"}
	done := make(chan error, 1)
	go func() { done <- sendLog(ctx, ch, types.LogEntry{Message: "blocked"}) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("send stayed blocked")
	}
	if len(ch) != 1 {
		t.Fatalf("unexpected channel contents: %d", len(ch))
	}
}
