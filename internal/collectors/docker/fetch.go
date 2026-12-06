package docker

import (
	"context"
	"fmt"

	"github.com/docker/docker/api/types/container"
	"github.com/vishnuprasad2004/argus/internal/types"
)

// FetchLogs pulls a bounded historical snapshot from a container.
func (d *DockerCollector) FetchLogs(ctx context.Context, target ContainerTarget, opts FetchOptions) ([]types.LogEntry, error) {
	reader, err := d.client.ContainerLogs(ctx, target.ID, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: false, Tail: opts.TailLines,
		Since: opts.Since, Timestamps: true,
	})
	if err != nil {
		return nil, fmt.Errorf("fetch logs: %w", err)
	}
	logs := make([]types.LogEntry, 0)
	err = readDockerStream(ctx, reader, func(line string) error {
		logs = append(logs, parseDockerLine(line, target))
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return logs, nil
}
