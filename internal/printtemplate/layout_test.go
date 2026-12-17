package printtemplate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoldenLayouts(t *testing.T) {
	cases := map[string]struct{ columns, dots int }{
		"kitchen_80":      {42, 504},
		"receipt_80":      {42, 504},
		"voucher_58":      {32, 384},
		"cash_closing_80": {42, 504},
		"receipt_58":      {32, 384},
	}
	files, err := filepath.Glob("testdata/*.envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(cases) {
		t.Fatalf("got %d envelopes, want %d", len(files), len(cases))
	}
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".envelope.json")
		params, ok := cases[name]
		if !ok {
			t.Fatalf("missing fixture parameters for %s", name)
		}
		envelope, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		layout, err := RenderEnvelopeToLayout(envelope, params.columns, params.dots)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		actual, err := MarshalCanonicalLayout(layout)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := os.ReadFile(filepath.Join("testdata", name+".layout.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, expected) {
			t.Fatalf("%s canonical layout mismatch\n got: %s\nwant: %s", name, actual, expected)
		}
	}
}

func TestParseEnvelopeRejectsUnknownVersion(t *testing.T) {
	_, err := ParseEnvelope([]byte(`{"schema":"tomapedidos.print-template","version":99,"template":{},"data":{},"assets":{}}`))
	if err == nil {
		t.Fatal("expected version rejection")
	}
}

func TestBuildLayoutRejectsUnknownBlock(t *testing.T) {
	input := []byte(`{"schema":"tomapedidos.print-template","version":1,"template":{"schema":"tomapedidos.print-template","version":1,"id":"x","revision":1,"kind":"kitchen_ticket","name":"X","paper":{"width_mm":80},"blocks":[{"type":"unknown","id":"u"}],"options":{"cut":"partial","feed_lines_before":3,"open_cash_drawer":false}},"data":{"business":{},"branch":{},"order":{},"customer":{},"items":[],"other_items":[],"totals":{},"payment":{},"cash_session":{},"cash_movements":[],"tracking":{}},"assets":{}}`)
	_, err := RenderEnvelopeToLayout(input, 42, 504)
	if err == nil {
		t.Fatal("expected unknown block rejection")
	}
}

func TestRenderESCposContainsExpectedCommands(t *testing.T) {
	layout := &Layout{Schema: LayoutName, Version: Version, Columns: 42, Warnings: []string{}, Operations: []Operation{
		{Type: "text", Text: "Ñandú", Style: &Style{Align: "center", Bold: true, Underline: false, Width: 1, Height: 1}},
		{Type: "feed", Lines: 3},
		{Type: "cut", Mode: "partial"},
	}}
	payload, err := RenderESCpos(layout, "cp850")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(payload, []byte{0x1b, 0x40}) {
		t.Fatalf("expected ESC @ prefix, got %x", payload[:2])
	}
	if !bytes.Contains(payload, []byte{0xa5, 'a', 'n', 'd', 0xa3}) {
		t.Fatalf("expected cp850 accents in payload: %x", payload)
	}
	if !bytes.HasSuffix(payload, []byte{0x1d, 0x56, 0x01}) {
		t.Fatalf("expected partial cut suffix: %x", payload)
	}
}

func TestRenderESCposSelectsFont(t *testing.T) {
	cases := []struct {
		name string
		font string
		want []byte
	}{
		{"compact", "compact", []byte{0x1b, 0x4d, 0x01}},
		{"standard", "standard", []byte{0x1b, 0x4d, 0x00}},
		{"default", "", []byte{0x1b, 0x4d, 0x00}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			layout := &Layout{Schema: LayoutName, Version: Version, Columns: 42, Warnings: []string{}, Operations: []Operation{
				{Type: "text", Text: "Ticket", Style: &Style{Align: "left", Width: 1, Height: 1, Font: testCase.font}},
			}}
			payload, err := RenderESCpos(layout, "cp850")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(payload, testCase.want) {
				t.Fatalf("expected font command %x in payload: %x", testCase.want, payload)
			}
		})
	}
}

func TestBusinessHeaderHonorsExplicitAlignment(t *testing.T) {
	envelope := func(style string) []byte {
		styleFragment := ""
		if style != "" {
			styleFragment = `,"style":{"align":"` + style + `","bold":false,"underline":false,"width":1,"height":1}`
		}
		return []byte(`{"schema":"tomapedidos.print-template","version":1,"template":{"schema":"tomapedidos.print-template","version":1,"id":"x","revision":1,"kind":"kitchen_ticket","name":"X","paper":{"width_mm":80},"blocks":[{"type":"business_header","id":"h","fields":["name"]` + styleFragment + `}],"options":{"cut":"partial","feed_lines_before":0,"open_cash_drawer":false}},"data":{"business":{"name":"ACME"},"branch":{},"order":{},"customer":{},"items":[],"other_items":[],"totals":{},"payment":{},"cash_session":{},"cash_movements":[],"tracking":{}},"assets":{}}`)
	}
	cases := []struct {
		name  string
		style string
		want  string
	}{
		{"defaults_to_center", "", "center"},
		{"respects_left", "left", "left"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			layout, err := RenderEnvelopeToLayout(envelope(testCase.style), 42, 504)
			if err != nil {
				t.Fatal(err)
			}
			if len(layout.Operations) == 0 || layout.Operations[0].Style == nil {
				t.Fatal("expected a styled text operation")
			}
			if layout.Operations[0].Style.Align != testCase.want {
				t.Fatalf("got align %q want %q", layout.Operations[0].Style.Align, testCase.want)
			}
		})
	}
}

func TestRenderPlainTextPadsAndPlacesQR(t *testing.T) {
	layout := &Layout{Schema: LayoutName, Version: Version, Columns: 10, Warnings: []string{}, Operations: []Operation{
		{Type: "text", Text: "Hola", Style: &Style{Align: "center", Bold: false, Underline: false, Width: 1, Height: 1}},
		{Type: "qr", Value: "URL", ModuleSize: 5, ErrorCorrection: "M"},
	}}
	payload, err := RenderPlainText(layout, false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(payload, []byte("   Hola   \r\n")) {
		t.Fatalf("expected centered line: %q", payload)
	}
	if !bytes.Contains(payload, []byte("[QR: URL]")) {
		t.Fatalf("expected QR placeholder: %q", payload)
	}
}
