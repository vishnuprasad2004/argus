package perfaudit

import (
	"context"
	"github.com/vishnuprasad2004/argus/internal/types"
	"runtime"
	"testing"
	"time"
)

func BenchmarkAuditChannel(b *testing.B) {
	for _, capacity := range []int{0, 100, 500} {
		b.Run(string(rune('A'+capacity/100)), func(b *testing.B) {
			ch := make(chan types.LogEntry, capacity)
			done := make(chan int, 1)
			go func() {
				n := 0
				for range ch {
					n++
				}
				done <- n
			}()
			e := New(Config{Seed: 42, Size: 160}).Event(0)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ch <- e
			}
			close(ch)
			n := <-done
			if n != b.N {
				b.Fatal(n)
			}
		})
	}
}
func TestAuditChannelCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan int, 1)
	done := make(chan struct{})
	started := make(chan struct{})
	go func() {
		defer close(done)
		ch <- 1
		close(started)
		select {
		case ch <- 2:
		case <-ctx.Done():
		}
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelable send stuck")
	}
	runtime.KeepAlive(ch)
}
