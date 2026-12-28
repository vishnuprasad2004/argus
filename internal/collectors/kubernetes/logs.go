package kubernetes

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vishnuprasad2004/argus/internal/types"
	"github.com/vishnuprasad2004/argus/pipeline"
	corev1 "k8s.io/api/core/v1"
)

const (
	DefaultLogTail  = 200
	MaxLogTail      = 2000
	maxLogLineBytes = 1024 * 1024
)

type LogOptions struct {
	TailLines int64 // zero uses DefaultLogTail
	Follow    bool  // follow if the current instance is running
	Previous  bool
}

// StreamLogs returns an ordered, bounded feed for either history or tail-and-follow.
// The producer closes both channels and sends exactly one completion (nil for EOF).
func (c *KubernetesCollector) StreamLogs(ctx context.Context, target Target, options LogOptions) (<-chan types.LogEntry, <-chan error) {
	logs := make(chan types.LogEntry, 32)
	done := make(chan error, 1)
	go func() {
		defer close(logs)
		defer close(done)
		done <- c.collectLogs(ctx, target, options, logs)
	}()
	return logs, done
}

func (c *KubernetesCollector) collectLogs(ctx context.Context, target Target, options LogOptions, logs chan<- types.LogEntry) error {
	contextName, namespace, pod, container := target.Context.Name, target.Namespace.Name, target.Pod.Name, target.Container.Name
	if contextName == "" || namespace == "" || pod == "" || container == "" {
		return errors.New("context, namespace, pod and container are required to read Kubernetes logs")
	}
	tail := options.TailLines
	if tail == 0 {
		tail = DefaultLogTail
	}
	if tail < 1 || tail > MaxLogTail {
		return fmt.Errorf("log tail must be between 1 and %d lines", MaxLogTail)
	}
	client, _, err := c.clientForContext(ctx, contextName)
	if err != nil {
		return err
	}

	follow := false
	if options.Follow && !options.Previous {
		// Refresh the runtime state so reconnect also works after a restart.
		containers, err := c.ListContainers(ctx, contextName, namespace, pod)
		if err != nil {
			return err
		}
		found := false
		for _, candidate := range containers {
			if candidate.Name == container {
				follow = candidate.State == "Running"
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("container %q no longer exists in pod %q; select a target again", container, pod)
		}
	}
	requestCtx := ctx
	if !follow {
		var cancel context.CancelFunc
		requestCtx, cancel = c.requestContext(ctx)
		defer cancel()
	}
	reader, err := client.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: container, TailLines: &tail, Timestamps: true,
		Previous: options.Previous, Follow: follow,
	}).Stream(requestCtx)
	if err != nil {
		return resourceError(fmt.Sprintf("read pod logs for %s/%s/%s (check pods/log access and container log availability)", namespace, pod, container), contextName, err)
	}
	return readLogStream(requestCtx, reader, func(line string) error {
		entry := parseLogLine(line, target, options.Previous)
		select {
		case logs <- entry:
			return nil
		case <-requestCtx.Done():
			return requestCtx.Err()
		}
	})
}

// readLogStream owns the response body. Closing it on cancellation releases a
// blocked Read, including when a reader does not observe the request context.
func readLogStream(ctx context.Context, reader io.ReadCloser, consume func(string) error) error {
	closeReader := sync.OnceFunc(func() { _ = reader.Close() })
	stop := context.AfterFunc(ctx, closeReader)
	defer func() {
		stop()
		closeReader()
	}()

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 32*1024), maxLogLineBytes+1)
	// Split only on LF. ScanLines would also strip a trailing CR from the payload.
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if len(data) == 0 {
			return 0, nil, nil
		}
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return i + 1, data[:i], nil
		}
		if atEOF {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := consume(scanner.Text()); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return fmt.Errorf("Kubernetes log line exceeds the %d-byte limit; try a smaller tail or inspect the container's log output: %w", maxLogLineBytes, err)
		}
		return fmt.Errorf("read Kubernetes log stream: %w", err)
	}
	return nil
}

func parseLogLine(line string, target Target, previous bool) types.LogEntry {
	entry := types.LogEntry{
		Source:  target.Namespace.Name + "/" + target.Pod.Name + "/" + target.Container.Name,
		Message: line,
		Metadata: map[string]string{
			"namespace": target.Namespace.Name, "pod": target.Pod.Name,
			"container": target.Container.Name, "previous": strconv.FormatBool(previous),
		},
	}
	if prefix, message, ok := strings.Cut(line, " "); ok {
		if timestamp, err := time.Parse(time.RFC3339Nano, prefix); err == nil {
			entry.Timestamp = timestamp
			entry.Message = message
		}
	}
	var stackTrace bool
	entry.Level, stackTrace = pipeline.LogSeverity(entry.Message)
	if stackTrace {
		entry.Metadata["is_stack_trace"] = "true"
	}
	return entry
}
