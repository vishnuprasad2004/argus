package docker

import (
	"fmt"
	"github.com/vishnuprasad2004/argus/internal/perfaudit"
	"github.com/vishnuprasad2004/argus/internal/types"
	"testing"
)

var auditEntry types.LogEntry

func BenchmarkAuditParser(b *testing.B) {
	g := perfaudit.New(perfaudit.Config{Seed: 42, Size: 160})
	lines := make([]string, 1000)
	for i := range lines {
		e := g.Event(i)
		lines[i] = fmt.Sprintf("%s %s", e.Timestamp.Format("2006-01-02T15:04:05.000Z"), e.Message)
	}
	target := ContainerTarget{ID: "audit", Name: "fixture", Image: "none"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		auditEntry = parseDockerLine(lines[i%len(lines)], target)
	}
}
