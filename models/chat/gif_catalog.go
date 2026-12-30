package chat

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The manifest indexes existing bundled reaction clips. Search terms never
// leave the service and no external provider credential is needed.
//
//go:embed gif_catalog.json
var gifManifest []byte

type clip struct {
	ID    string `json:"id"`
	Emoji string `json:"emoji"`
	Tags  string `json:"tags"`
}

func (c clip) document() Emoticon {
	return Emoticon{Kind: "gif", ID: c.ID, URL: "/static/telegram/gifs/" + c.ID + ".mp4", Emoji: c.Emoji, Width: 384, Height: 384}
}

var clips = func() []clip {
	var rows []clip
	if err := json.Unmarshal(gifManifest, &rows); err != nil {
		panic("invalid embedded reaction catalog: " + err.Error())
	}
	return rows
}()

func catalogGIF(id string) (Emoticon, bool) {
	for _, row := range clips {
		if row.ID == id {
			return row.document(), true
		}
	}
	return Emoticon{}, false
}

type GIFPage struct {
	Documents  []Emoticon `json:"documents"`
	NextOffset string     `json:"nextOffset"`
}

var ErrInvalidGIFSearch = errors.New("invalid reaction search")

func normalizeGIFQuery(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "\ufe0f", "")
}

func SearchGIFs(query, offset string) (GIFPage, error) {
	const pageSize = 18
	page := GIFPage{Documents: make([]Emoticon, 0, pageSize)}
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 120 {
		return page, ErrInvalidGIFSearch
	}
	start := 0
	if offset != "" {
		n, err := strconv.Atoi(offset)
		if err != nil || n < 0 || n > len(clips) || strconv.Itoa(n) != offset {
			return page, ErrInvalidGIFSearch
		}
		start = n
	}
	terms := strings.Fields(normalizeGIFQuery(query))
	for i := start; i < len(clips); i++ {
		row := clips[i]
		tags := normalizeGIFQuery(row.Tags + " " + row.Emoji)
		match := true
		for _, term := range terms {
			if !strings.Contains(tags, term) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if len(page.Documents) == pageSize {
			page.NextOffset = strconv.Itoa(i)
			break
		}
		page.Documents = append(page.Documents, row.document())
	}
	return page, nil
}
