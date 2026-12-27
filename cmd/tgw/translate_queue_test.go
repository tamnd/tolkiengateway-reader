package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tamnd/llm/queue"
)

func TestEnqueueTranslationsSkipsCurrentPages(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("content/en/main/C/Current.md", "---\nrevision_id: 2\nshort_description: \"English description\"\n---\n\nCurrent English body\n")
	write("content/vi/main/C/Current.md", "---\nrevision_id: 2\nshort_description: \"Mô tả tiếng Việt\"\n---\n\nBản dịch hiện tại\n")
	write("content/en/main/S/Stale.md", "---\nrevision_id: 3\n---\n\nNew English body\n")
	write("content/vi/main/S/Stale.md", "---\nrevision_id: 2\n---\n\nBản dịch cũ\n")
	write("content/en/main/M/Missing.md", "---\nrevision_id: 1\n---\n\nMissing translation\n")
	q, err := queue.Open(filepath.Join(root, ".tgw", "queue"), "translate")
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueTranslations(q, root, "en", "vi", "test-prompt", []string{"main"}); err != nil {
		t.Fatal(err)
	}
	stats, err := q.Stats("translate")
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total() != 2 {
		t.Fatalf("wanted only stale and missing pages queued, got %d jobs", stats.Total())
	}
}
