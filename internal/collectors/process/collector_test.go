package process

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vishnuprasad2004/argus/internal/types"
)

func TestPipeStreamCancellationWhenConsumerIsSlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	logs := make(chan types.LogEntry, 1)
	logs <- types.LogEntry{Message: "fills channel"}
	p := &ProcessCollector{workingDir: t.TempDir()}
	done := make(chan error, 1)
	go func() { done <- p.pipeStream(ctx, reader, "INFO", logs) }()
	writeDone := make(chan error, 1)
	go func() { _, err := io.WriteString(writer, "blocked line\n"); writeDone <- err }()
	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("scanner did not receive test line")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("producer remained blocked on full log channel")
	}
	_ = writer.Close()
}

func TestPipeStreamStopsWhenCommandCancellationClosesPipe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	p := &ProcessCollector{workingDir: t.TempDir()}
	logs := make(chan types.LogEntry, 1)
	done := make(chan error, 1)
	go func() { done <- p.pipeStream(ctx, reader, "INFO", logs) }()
	cancel()
	// CommandContext closes the OS pipe after cancellation; emulate that ownership here.
	_ = writer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pipe reader did not terminate after cancellation")
	}
}

func TestPipeScannerErrorCancelsOwningProcessContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &ProcessCollector{workingDir: t.TempDir(), cancel: cancel}
	reader, writer := io.Pipe()
	logs := make(chan types.LogEntry, 1)
	done := make(chan error, 1)
	go func() { done <- p.pipeStream(ctx, reader, "INFO", logs) }()
	go func() { _, _ = io.WriteString(writer, strings.Repeat("x", 1024*1024+1)+"\n") }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected scanner size error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("scanner did not reject oversized line")
	}
	if ctx.Err() == nil {
		t.Fatal("scanner failure did not cancel command context")
	}
	_ = writer.Close()
}

func TestRepeatedProcessCollectorStartupAndShutdown(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unsupported process test platform")
	}
	for i := 0; i < 3; i++ {
		dir := t.TempDir()
		file, err := os.Create(filepath.Join(dir, "session.log"))
		if err != nil {
			t.Fatal(err)
		}
		p := &ProcessCollector{workingDir: dir, logFile: file}
		command := "cmd /c echo lifecycle-ok"
		if runtime.GOOS != "windows" {
			command = "printf lifecycle-ok"
		}
		logs, results, err := p.Start(context.Background(), command)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for entry := range logs {
			got = append(got, entry.Message)
		}
		select {
		case result := <-results:
			if result.Err != nil {
				t.Fatalf("run %d: %v", i, result.Err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("process did not finish")
		}
		select {
		case <-p.Done():
		case <-time.After(time.Second):
			t.Fatal("collector coordinator did not terminate")
		}
		if !strings.Contains(strings.Join(got, "\n"), "lifecycle-ok") {
			t.Fatalf("unexpected output: %v", got)
		}
		if p.logFile != nil {
			t.Fatal("log file remained open")
		}
	}
}
