package chat

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestCatalogPagesContainPlayableLocalResourcesAndRoundTrip(t *testing.T) {
	seen := map[string]bool{}
	for offset := ""; ; {
		page, err := SearchGIFs("", offset)
		if err != nil || len(page.Documents) == 0 || len(page.Documents) > 18 {
			t.Fatalf("page %q: %v", offset, err)
		}
		for _, doc := range page.Documents {
			if seen[doc.ID] || len(doc.ID) != 64 {
				t.Fatalf("bad reaction ID %q", doc.ID)
			}
			seen[doc.ID] = true
			data, err := os.ReadFile("../.." + doc.URL)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) != doc.ID || len(data) < 12 || string(data[4:8]) != "ftyp" || !bytes.Contains(data, []byte("avc1")) {
				t.Errorf("invalid MP4 %s", doc.ID)
			}
			raw, err := json.Marshal(map[string]Emoticon{"emoticon": doc})
			if err != nil {
				t.Fatal(err)
			}
			got, err := ParseEmoticonExtras([]string{string(raw)})
			if err != nil || got == nil || *got != doc {
				t.Fatalf("cannot send %+v: %v", doc, err)
			}
		}
		if page.NextOffset == "" {
			break
		}
		if offset == page.NextOffset {
			t.Fatal("cursor did not advance")
		}
		offset = page.NextOffset
	}
	if len(seen) != len(clips) {
		t.Fatalf("listed %d of %d clips", len(seen), len(clips))
	}
}

func TestCatalogSearchAndIDValidation(t *testing.T) {
	for _, query := range []string{"heart", "MERHABA", "ضحك", "❤", "❤️", "birthday party"} {
		page, err := SearchGIFs(query, "")
		if err != nil || len(page.Documents) == 0 {
			t.Errorf("no results for %q: %v", query, err)
		}
	}
	for _, offset := range []string{"-1", "99", "a", "+02"} {
		if _, err := SearchGIFs("", offset); err == nil {
			t.Errorf("accepted %q", offset)
		}
	}
	if _, err := SearchGIFs(strings.Repeat("ç", 121), ""); err == nil {
		t.Error("accepted long query")
	}
	empty, err := SearchGIFs("missing-result", "")
	if err != nil || empty.Documents == nil || len(empty.Documents) != 0 || empty.NextOffset != "" {
		t.Fatal("invalid empty page")
	}
	other := clips[0].document()
	other.URL = clips[1].document().URL
	raw, _ := json.Marshal(map[string]Emoticon{"emoticon": other})
	if _, err := ParseEmoticonExtras([]string{string(raw)}); err == nil {
		t.Error("accepted mismatched GIF ID and path")
	}
}
