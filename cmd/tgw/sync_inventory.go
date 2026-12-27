package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// syncInventory uses the same rendered-page converter as the initial crawl.
// It compares every live page ID and revision with the committed English file,
// so a missed schedule or an expired recentchanges window cannot lose edits.
func syncInventory(ctx context.Context, client pageFetcher, root, lang string, items []inventoryItem, images map[string]imageRecord) error {
	if len(items) == 0 {
		return fmt.Errorf("wiki returned an empty content inventory; refusing to prune the corpus")
	}
	paths := corpusPaths(items)
	links := newCorpusLinks(items, paths)
	outRoot := filepath.Join(root, "content", lang)
	expected := make(map[string]bool, len(paths))
	updated, unchanged := 0, 0
	for _, item := range items {
		rel, ok := paths[item.PageID]
		if !ok {
			continue
		}
		target := filepath.Join(outRoot, filepath.FromSlash(rel))
		expected[target] = true
		if item.Redirect {
			doc := renderRedirect(item, links, rel)
			if old, err := os.ReadFile(target); err == nil && string(old) == doc {
				unchanged++
				continue
			}
			if err := atomicWrite(target, []byte(doc)); err != nil {
				return err
			}
			updated++
			continue
		}
		revision, err := corpusRevision(target)
		if err != nil {
			return err
		}
		if revision == item.Revision && revision != 0 {
			unchanged++
			continue
		}
		page, err := parsePage(ctx, client, item)
		if err != nil {
			return fmt.Errorf("parse %q: %w", item.Title, err)
		}
		if page.PageID != item.PageID || page.Revision < item.Revision {
			return fmt.Errorf("%q returned an unexpected rendered revision: inventory page %d revision %d, rendered page %d revision %d", item.Title, item.PageID, item.Revision, page.PageID, page.Revision)
		}
		if page.Revision != item.Revision {
			fmt.Printf("sync: %q advanced from revision %d to %d during inventory\n", item.Title, item.Revision, page.Revision)
		}
		var file *imageRecord
		if item.Namespace == 6 {
			name := strings.ReplaceAll(strings.TrimPrefix(item.Title, "File:"), " ", "_")
			if record, ok := images[name]; ok {
				file = &record
			}
		}
		if err := atomicWrite(target, []byte(renderPageMarkdown(page, item.Props, file, links, rel))); err != nil {
			return err
		}
		updated++
		if updated%100 == 0 {
			fmt.Printf("sync: %d pages updated\n", updated)
		}
	}
	if err := mergeSyncTemplateStyles(root, links.styles); err != nil {
		return err
	}
	pruned, err := pruneAbsentPages(outRoot, expected)
	if err != nil {
		return err
	}
	if lang == "en" {
		// A deleted English page has no translation to display. Remove the
		// matching Vietnamese file, too, so the two trees stay aligned.
		viExpected := make(map[string]bool, len(expected))
		for english := range expected {
			rel, err := filepath.Rel(outRoot, english)
			if err != nil {
				return err
			}
			viExpected[filepath.Join(root, "content", "vi", rel)] = true
		}
		viRoot := filepath.Join(root, "content", "vi")
		if _, err := pruneAbsentPages(viRoot, viExpected); err != nil {
			return err
		}
		if _, err := pruneStaleTranslations(outRoot, viRoot); err != nil {
			return err
		}
	}
	fmt.Printf("sync: %d updated, %d unchanged, %d removed English pages\n", updated, unchanged, pruned)
	return nil
}

func pruneStaleTranslations(englishRoot, translatedRoot string) (int, error) {
	removed := 0
	err := filepath.WalkDir(translatedRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(translatedRoot, path)
		if err != nil {
			return err
		}
		english, err := os.ReadFile(filepath.Join(englishRoot, rel))
		if err != nil {
			return err
		}
		translated, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if sameSourceIdentity(string(english), string(translated)) {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		removed++
		return nil
	})
	return removed, err
}

func corpusRevision(path string) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	if !scanner.Scan() || scanner.Text() != "---" {
		return 0, nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "---" {
			break
		}
		if value, ok := strings.CutPrefix(line, "revision_id:"); ok {
			revision, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return 0, fmt.Errorf("%s: invalid revision_id: %w", path, err)
			}
			return revision, nil
		}
	}
	return 0, scanner.Err()
}

func pruneAbsentPages(root string, expected map[string]bool) (int, error) {
	removed := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".md" || expected[path] {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		removed++
		return nil
	})
	return removed, err
}

// A partial sync must not replace the stylesheet gathered by a full crawl.
// Append only styles not yet in that file.
func mergeSyncTemplateStyles(root string, styles map[string]string) error {
	if len(styles) == 0 {
		return nil
	}
	path := filepath.Join(root, filepath.FromSlash(templateStylesPath))
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	keys := make([]string, 0, len(styles))
	for key := range styles {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.Write(old)
	if len(old) == 0 {
		b.WriteString("/* TemplateStyles from Tolkien Gateway (CC BY-SA 4.0), gathered by tgw sync. */\n")
	}
	for _, key := range keys {
		marker := "/* " + strings.ReplaceAll(key, "*/", "* /") + " */\n"
		if strings.Contains(string(old), marker) {
			continue
		}
		fmt.Fprintf(&b, "%s%s\n", marker, strings.TrimSpace(styles[key]))
	}
	if b.String() == string(old) {
		return nil
	}
	return atomicWrite(path, []byte(b.String()))
}
