package file

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchLogsHonorsCanceledContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	collector, err := NewFileCollector(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := collector.FetchLogs(ctx, FetchOptions{FullFile: true}); err == nil {
		t.Fatal("expected context cancellation")
	}
}

func TestFetchLogsClosesFileAfterSuccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	if err := os.WriteFile(path, []byte("one\ntwo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	collector, err := NewFileCollector(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collector.FetchLogs(context.Background(), FetchOptions{FullFile: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatalf("file remained open after fetch: %v", err)
	}
}
