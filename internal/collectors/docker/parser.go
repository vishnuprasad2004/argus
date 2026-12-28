package docker

import (
	"github.com/vishnuprasad2004/argus/internal/types"
	"github.com/vishnuprasad2004/argus/pipeline"
	"strings"
	"time"
)

// parseDockerLine turns one raw docker log line into a clean LogEntry
// raw format from docker: "2024-01-15T10:23:45.123456789Z some message here"
func parseDockerLine(raw string, target ContainerTarget) types.LogEntry {
	entry := types.LogEntry{
		Source:    target.Name,
		Timestamp: time.Now(),
		Level:     "INFO",
		Message:   raw, // default: use whole line as message
		Metadata: map[string]string{
			"container_id": target.ID,
			"image":        target.Image,
		},
	}

	// Strategy 1: Docker timestamp prefix
	// format: "2024-01-15T10:23:45.123Z rest of message"
	parts := strings.SplitN(raw, " ", 2)
	if len(parts) == 2 {
		t, err := time.Parse(time.RFC3339Nano, parts[0])
		if err == nil {
			entry.Timestamp = t
			entry.Message = parts[1]
			raw = parts[1] // update raw so level detection below uses clean message
		}
	}

	var stackTrace bool
	entry.Level, stackTrace = pipeline.LogSeverity(raw)
	if stackTrace {
		entry.Metadata["is_stack_trace"] = "true"
	}
	return entry
}
