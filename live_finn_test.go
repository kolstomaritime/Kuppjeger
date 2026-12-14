package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// KJ_LIVE=<out dir> go test -run TestLiveFinnShape – runs on the Windows test
// machine (which can reach FINN) and writes what FINN sends for each vehicle market.
func TestLiveFinnShape(t *testing.T) {
	out := os.Getenv("KJ_LIVE")
	if out == "" {
		t.Skip()
	}
	os.MkdirAll(out, 0o755)
	for _, m := range []string{"car", "mc", "boat", "caravan"} {
		u := "https://www.finn.no/mobility/search/" + m
		html, err := fetchPage(u)
		if err != nil {
			t.Logf("%s: %v", m, err)
			continue
		}
		var b strings.Builder
		info, err := parseSearchInfo(html)
		if err != nil {
			fmt.Fprintf(&b, "parseSearchInfo: %v\n", err)
		} else {
			fmt.Fprintf(&b, "%s: %d hits\n", m, info.Total)
			for _, f := range info.Filters {
				fmt.Fprintf(&b, "\nFILTER %q name=%q type=%s\n", f.Display, f.Name, f.Type)
				var walk func(items []FilterItem, depth int)
				walk = func(items []FilterItem, depth int) {
					for i, it := range items {
						if depth > 0 && i >= 12 {
							fmt.Fprintf(&b, "%s…\n", strings.Repeat("  ", depth+1))
							break
						}
						fmt.Fprintf(&b, "%s- %s  name=%s value=%s hits=%d\n", strings.Repeat("  ", depth+1), it.Display, it.Name, it.Value, it.Hits)
						if depth < 1 && f.Name != "make" && f.Name != "location" {
							walk(it.Items, depth+1)
						}
					}
				}
				walk(f.Items, 0)
			}
		}
		os.WriteFile(filepath.Join(out, m+"-filters.txt"), []byte(b.String()), 0o644)
		// two raw listings, every field FINN sends
		for _, blk := range scriptJSON.FindAllStringSubmatch(html, -1) {
			v := decodeBlock(blk[1])
			obj := findSearchObject(v, 0)
			if obj == nil {
				continue
			}
			if docs, ok := obj["docs"].([]any); ok && len(docs) > 1 {
				js, _ := json.MarshalIndent(docs[:2], "", "  ")
				os.WriteFile(filepath.Join(out, m+"-docs.json"), js, 0o644)
				break
			}
		}
	}
}
