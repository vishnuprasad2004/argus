package pipeline

import "strings"

// LogSeverity identifies common severity markers without changing the message.
func LogSeverity(raw string) (level string, stackTrace bool) {
	level = "INFO"
	// Strategy 2: detect level from common unstructured patterns
	upper := strings.ToUpper(raw)
	switch {
	case strings.Contains(upper, "FATAL") ||
		strings.Contains(upper, "PANIC") ||
		strings.Contains(upper, "NPM ERROR") || // npm error lines
		strings.Contains(upper, "UNHANDLEDREJECTION"):
		level = "ERROR"

	case strings.Contains(upper, "ERROR") ||
		strings.Contains(upper, "ERR!") || // node style
		strings.Contains(upper, "EXCEPTION") ||
		strings.Contains(upper, "SIGNAL SIGTERM"): // process killed
		level = "ERROR"

	case strings.Contains(upper, "WARN") ||
		strings.Contains(upper, "WARNING") ||
		strings.Contains(upper, "DEPRECATED"):
		level = "WARN"

	case strings.Contains(upper, "DEBUG") ||
		strings.Contains(upper, "VERBOSE"):
		level = "DEBUG"
	}

	// Strategy 3: stack trace lines — keep as ERROR, group them
	// lines starting with "at " are JS/Java stack frames
	if strings.HasPrefix(strings.TrimSpace(raw), "at ") {
		level = "ERROR" // stack trace = belongs to an error
		stackTrace = true
	}

	return level, stackTrace
}
