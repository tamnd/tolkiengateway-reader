package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/tamnd/tolkiengateway-reader/internal/fetch"
)

// runSync compares the live inventory with the corpus, including new pages
// and revisions older than the recentchanges retention window.
func runSync(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	root := fs.String("corpus", corpusRoot(), "corpus repository")
	base := fs.String("base-url", baseURL, "Tolkien Gateway base URL")
	lang := fs.String("lang", "en", "source language directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	client, err := fetch.NewClient(ctx, strings.TrimRight(*base, "/"))
	if err != nil {
		return fmt.Errorf("warm a session: %w", err)
	}
	namespaces, err := parseNamespaces(defaultNamespaces)
	if err != nil {
		return err
	}
	items, err := crawlInventory(ctx, client, namespaces)
	if err != nil {
		return err
	}
	imageDir, err := os.MkdirTemp("", "tgw-sync-images-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(imageDir)
	imagePath := filepath.Join(imageDir, "images.jsonl")
	if err := listImages(ctx, client, imagePath); err != nil {
		return err
	}
	records, err := readImageRecords(imagePath)
	if err != nil {
		return err
	}
	images := make(map[string]imageRecord, len(records))
	for _, record := range records {
		images[record.Name] = record
	}
	if err := syncInventory(ctx, client, *root, *lang, items, images); err != nil {
		return err
	}
	pages, err := allPages(ctx, client, 500)
	if err != nil {
		return err
	}
	if err := writePageManifest(*root, pages); err != nil {
		return err
	}
	return writePageReport(*root, len(pages))
}

func fetchRawPage(ctx context.Context, client pageFetcher, title string) (rawPage, error) {
	values := url.Values{}
	values.Set("action", "query")
	values.Set("prop", "revisions|info")
	values.Set("rvprop", "content|ids")
	values.Set("rvslots", "main")
	values.Set("inprop", "url")
	values.Set("titles", title)
	values.Set("format", "json")
	resp, err := client.Get(ctx, apiPath+"?"+values.Encode())
	if err != nil {
		return rawPage{}, fmt.Errorf("fetch page %q: %w", title, err)
	}
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return rawPage{}, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if fetch.Challenged(resp) {
			return rawPage{}, fmt.Errorf("page %q is still behind the Cloudflare challenge", title)
		}
		return rawPage{}, fmt.Errorf("page %q returned HTTP %d", title, resp.StatusCode)
	}
	var result struct {
		Query struct {
			Pages map[string]struct {
				Title     string `json:"title"`
				PageID    int    `json:"pageid"`
				Namespace int    `json:"ns"`
				FullURL   string `json:"fullurl"`
				Revisions []struct {
					Revision int `json:"revid"`
					Slots    struct {
						Main struct {
							Content string `json:"*"`
						} `json:"main"`
					} `json:"slots"`
				} `json:"revisions"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return rawPage{}, fmt.Errorf("decode page %q: %w", title, err)
	}
	for _, p := range result.Query.Pages {
		if p.PageID == 0 || len(p.Revisions) == 0 {
			return rawPage{}, fmt.Errorf("page %q was not found or has no revision", title)
		}
		page := rawPage{Title: p.Title, PageID: p.PageID, Namespace: p.Namespace, Revision: p.Revisions[0].Revision, Wikitext: p.Revisions[0].Slots.Main.Content, SourceURL: p.FullURL}
		page.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(page.Wikitext)))
		return page, nil
	}
	return rawPage{}, fmt.Errorf("page %q was not found", title)
}

func firstLetter(title string) string {
	runes := []rune(title)
	if len(runes) == 0 {
		return "_"
	}
	letter := strings.ToUpper(string(runes[0]))
	if letter < "A" || letter > "Z" {
		return "_"
	}
	return letter
}
