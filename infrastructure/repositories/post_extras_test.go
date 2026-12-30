package repositories

import (
	"bytes"
	"core/models/chat"
	"encoding/json"
	"testing"
)

func TestPostExtrasValidateReactionAndPreserveOtherValues(t *testing.T) {
	page, err := chat.SearchGIFs("hello", "")
	if err != nil || len(page.Documents) == 0 {
		t.Fatalf("missing clips: %v", err)
	}
	document := page.Documents[0]
	document.Width = 21
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	content := `{"event_id":9223372036854775807,"tags":["coffee"],"emoticon":` + string(encoded) + `}`
	got, err := validatedPostExtras([]string{content})
	if err != nil || !bytes.Contains(got, []byte("9223372036854775807")) ||
		!bytes.Contains(got, []byte(`"tags":["coffee"]`)) || !bytes.Contains(got, []byte(`"width":384`)) {
		t.Fatalf("invalid post extras: %s, %v", got, err)
	}
	for _, invalid := range [][]string{
		{content, content}, {`{"emoticon":null}`}, {`{"emoticon":{"kind":"gif","id":"a","url":"https://invalid.example/f.gif"}}`},
	} {
		if _, err := validatedPostExtras(invalid); err == nil {
			t.Errorf("accepted %v", invalid)
		}
	}
}
