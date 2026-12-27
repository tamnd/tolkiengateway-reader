package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncInventoryAddsChangesAndPrunesMissingPages(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("content/en/main/B/Bilbo_Baggins.md", "---\nrevision_id: 1\n---\n\nOld text\n")
	write("content/vi/main/B/Bilbo_Baggins.md", "---\nrevision_id: 1\n---\n\nBản cũ\n")
	write("content/en/main/O/Old_page.md", "---\nrevision_id: 1\n---\n\nOld\n")
	write("content/vi/main/O/Old_page.md", "---\nrevision_id: 1\n---\n\nCũ\n")
	items := []inventoryItem{
		{Title: "Bilbo Baggins", PageID: 1, Namespace: 0, Revision: 2, Timestamp: "2026-12-27T00:00:00Z"},
		{Title: "New page", PageID: 2, Namespace: 0, Revision: 3, Redirect: true, Target: "Bilbo Baggins"},
	}
	requests := 0
	client := pageFetcherFunc(func(_ context.Context, path string) (*http.Response, error) {
		u, err := url.Parse(path)
		if err != nil {
			return nil, err
		}
		if u.Query().Get("action") != "parse" || u.Query().Get("pageid") != "1" {
			t.Fatalf("unexpected API request: %s", path)
		}
		requests++
		body := `{"parse":{"title":"Bilbo Baggins","pageid":1,"revid":2,"displaytitle":"Bilbo Baggins","text":"<p>Bilbo went home.</p>","wikitext":"Bilbo went home."}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if err := syncInventory(context.Background(), client, root, "en", items, nil); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("wanted one rendered-page request, got %d", requests)
	}
	updated, err := os.ReadFile(filepath.Join(root, "content/en/main/B/Bilbo_Baggins.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), "revision_id: 2") || !strings.Contains(string(updated), "Bilbo went home") {
		t.Fatalf("English page did not refresh: %s", updated)
	}
	if _, err := os.Stat(filepath.Join(root, "content/en/main/N/New_page.md")); err != nil {
		t.Fatalf("new redirect missing: %v", err)
	}
	for _, rel := range []string{"content/en/main/O/Old_page.md", "content/vi/main/O/Old_page.md", "content/vi/main/B/Bilbo_Baggins.md"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("obsolete page still present: %s (%v)", rel, err)
		}
	}
}

func TestSyncInventoryRejectsEmptyInventory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "content", "en", "main", "E", "Existing.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syncInventory(context.Background(), nil, root, "en", nil, nil); err == nil {
		t.Fatal("empty inventory should fail")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("existing page was removed: %v", err)
	}
}
