package docker

import (
	"bufio"
	"context"
	"fmt"
	"io"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/vishnuprasad2004/argus/internal/types"
)

// Stream returns a bounded log stream and a one-result completion channel.
// The producer owns and closes both channels; sends stop promptly on ctx cancellation.
func (d *DockerCollector) Stream(ctx context.Context, target ContainerTarget) (<-chan types.LogEntry, <-chan error) {
	logs := make(chan types.LogEntry, 100)
	errs := make(chan error, 1)
	go func() {
		defer close(logs)
		defer close(errs)
		reader, err := d.client.ContainerLogs(ctx, target.ID, container.LogsOptions{
			ShowStdout: true, ShowStderr: true, Follow: true, Tail: "50", Timestamps: true,
		})
		if err != nil {
			errs <- fmt.Errorf("container logs: %w", err)
			return
		}
		err = readDockerStream(ctx, reader, func(line string) error {
			entry := parseDockerLine(line, target)
			return sendLog(ctx, logs, entry)
		})
		if err == nil {
			err = fmt.Errorf("container %s stopped", target.Name)
		} else if ctx.Err() != nil {
			err = ctx.Err()
		}
		errs <- err
	}()
	return logs, errs
}

func sendLog(ctx context.Context, logs chan<- types.LogEntry, entry types.LogEntry) error {
	select {
	case logs <- entry:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// readDockerStream owns reader and joins the Docker multiplexing copier before returning.
func readDockerStream(ctx context.Context, reader io.ReadCloser, consume func(string) error) error {
	pr, pw := io.Pipe()
	copyDone := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, reader)
		_ = pw.CloseWithError(err)
		copyDone <- err
	}()
	cancelDone := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			_ = reader.Close()
			_ = pr.CloseWithError(ctx.Err())
		case <-cancelDone:
		}
	}()
	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var consumeErr error
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			consumeErr = err
			break
		}
		if err := consume(scanner.Text()); err != nil {
			consumeErr = err
			break
		}
	}
	scanErr := scanner.Err()
	if consumeErr != nil || scanErr != nil {
		_ = reader.Close()
		_ = pr.CloseWithError(io.ErrClosedPipe)
	}
	copyErr := <-copyDone
	close(cancelDone)
	<-watcherDone
	_ = reader.Close()
	_ = pr.Close()
	if consumeErr != nil {
		return consumeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if scanErr != nil {
		return fmt.Errorf("docker log scanner: %w", scanErr)
	}
	if copyErr != nil && ctx.Err() == nil {
		return fmt.Errorf("docker log stream copy: %w", copyErr)
	}
	return nil
}
