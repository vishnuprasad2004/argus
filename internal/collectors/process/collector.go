package process

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vishnuprasad2004/argus/internal/types"
)

func NewProcessCollector() (*ProcessCollector, error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("cannot get working directory: %w", err)
	}
	logPath := filepath.Join(workingDir, ".argus-session.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("cannot create log file: %w", err)
	}
	fmt.Printf("✓ Session logs will be saved to: %s\n", logPath)
	return &ProcessCollector{workingDir: workingDir, logFile: logFile}, nil
}

func (p *ProcessCollector) Start(parent context.Context, command string) (<-chan types.LogEntry, <-chan ProcessResult, error) {
	parts := strings.Fields(command)
	if len(parts) == 0 {
		p.closeFile()
		return nil, nil, fmt.Errorf("empty command")
	}
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return nil, nil, fmt.Errorf("process collector cannot be started more than once")
	}
	p.started = true
	ctx, cancel := context.WithCancel(parent)
	p.cancel = cancel
	p.mu.Unlock()
	p.cmd = exec.CommandContext(ctx, parts[0], parts[1:]...)
	p.cmd.Dir = p.workingDir
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		p.closeFile()
		return nil, nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := p.cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		p.closeFile()
		return nil, nil, fmt.Errorf("stderr pipe: %w", err)
	}
	if err := p.cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		p.closeFile()
		return nil, nil, fmt.Errorf("failed to start '%s': %w", command, err)
	}
	fmt.Printf("✓ Process started (PID %d): %s\n", p.cmd.Process.Pid, command)
	logs := make(chan types.LogEntry, 100)
	results := make(chan ProcessResult, 1)
	var readers sync.WaitGroup
	readerErrs := make(chan error, 2)
	readers.Add(2)
	go func() { defer readers.Done(); readerErrs <- p.pipeStream(ctx, stdout, "INFO", logs) }()
	go func() { defer readers.Done(); readerErrs <- p.pipeStream(ctx, stderr, "ERROR", logs) }()
	p.done = make(chan struct{})
	go func() {
		defer close(p.done)
		readers.Wait()
		readErr1, readErr2 := <-readerErrs, <-readerErrs
		waitErr := p.cmd.Wait()
		if readErr1 != nil {
			waitErr = errorsJoin(waitErr, readErr1)
		}
		if readErr2 != nil {
			waitErr = errorsJoin(waitErr, readErr2)
		}
		p.closeFile()
		close(logs)
		result := ProcessResult{Err: waitErr, Message: "Process exited cleanly (code 0)"}
		if p.cmd.ProcessState != nil {
			result.ExitCode = p.cmd.ProcessState.ExitCode()
		}
		if waitErr != nil {
			result.Message = fmt.Sprintf("Process exited (code %d): %v", result.ExitCode, waitErr)
		}
		results <- result
		close(results)
	}()
	return logs, results, nil
}

func errorsJoin(a, b error) error {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return fmt.Errorf("%v; %w", a, b)
}

func (p *ProcessCollector) pipeStream(ctx context.Context, pipe io.ReadCloser, level string, logs chan<- types.LogEntry) error {
	defer pipe.Close()
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		entry := types.LogEntry{Timestamp: time.Now(), Level: level, Source: "process", Message: line, Metadata: map[string]string{"working_dir": p.workingDir}}
		if level == "INFO" {
			upper := strings.ToUpper(line)
			switch {
			case strings.Contains(upper, "ERROR") || strings.Contains(upper, "FATAL") || strings.Contains(upper, "EXCEPTION") || strings.Contains(upper, "PANIC"):
				entry.Level = "ERROR"
			case strings.Contains(upper, "WARN"):
				entry.Level = "WARN"
			}
		}
		if p.logFile != nil {
			_, _ = fmt.Fprintf(p.logFile, "[%s][%s] %s\n", entry.Timestamp.Format("15:04:05"), entry.Level, line)
		}
		select {
		case logs <- entry:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := scanner.Err(); err != nil {
		p.mu.Lock()
		cancel := p.cancel
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return fmt.Errorf("scan process output: %w", err)
	}
	return nil
}

func (p *ProcessCollector) Kill() error {
	p.mu.Lock()
	cancel := p.cancel
	cmd := p.cmd
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		return cmd.Process.Kill()
	}
	return nil
}

func (p *ProcessCollector) closeFile() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.logFile != nil {
		_ = p.logFile.Close()
		p.logFile = nil
	}
}

func (p *ProcessCollector) Done() <-chan struct{} { return p.done }
func (p *ProcessCollector) LogFilePath() string {
	return filepath.Join(p.workingDir, ".argus-session.log")
}
