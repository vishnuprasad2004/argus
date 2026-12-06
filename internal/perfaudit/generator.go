// Package perfaudit contains investigation-only deterministic workloads.
package perfaudit

import (
	"fmt"
	"github.com/vishnuprasad2004/argus/internal/types"
	"math/rand"
	"strings"
	"time"
)

type Config struct {
	Seed           int64
	Size           int
	Weights        [4]int // INFO, WARN, ERROR, DEBUG; defaults to 70/15/10/5.
	MultilineEvery int
}
type Generator struct {
	c Config
	r *rand.Rand
}

func New(c Config) *Generator {
	if c.Size < 32 {
		c.Size = 32
	}
	if c.Weights == [4]int{} {
		c.Weights = [4]int{70, 15, 10, 5}
	}
	for _, w := range c.Weights {
		if w < 0 {
			panic("negative weight")
		}
	}
	return &Generator{c, rand.New(rand.NewSource(c.Seed))}
}
func (g *Generator) Event(id int) types.LogEntry {
	levels := [4]string{"INFO", "WARN", "ERROR", "DEBUG"}
	total := 0
	for _, w := range g.c.Weights {
		total += w
	}
	n := g.r.Intn(total)
	level := levels[0]
	for i, w := range g.c.Weights {
		n -= w
		if n < 0 {
			level = levels[i]
			break
		}
	}
	prefix := fmt.Sprintf("event=%09d level=%s ", id, level)
	size := g.c.Size + g.r.Intn(17) - 8
	msg := prefix + strings.Repeat("x", max(0, size-len(prefix)))
	if g.c.MultilineEvery > 0 && id%g.c.MultilineEvery == 0 {
		msg += "\n at audit.handler(fixture.go:42)"
	}
	return types.LogEntry{Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(id) * time.Millisecond), Level: level, Source: "audit", Message: msg}
}
