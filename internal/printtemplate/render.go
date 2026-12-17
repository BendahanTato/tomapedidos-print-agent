package printtemplate

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/tomapedidos/print-agent/internal/escpos"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/transform"
)

func alignmentCode(align string) int {
	switch align {
	case "center":
		return 1
	case "right":
		return 2
	default:
		return 0
	}
}

func fontCode(font string) bool {
	return font == "compact"
}

func eccByte(level string) byte {
	switch level {
	case "L":
		return '0'
	case "Q":
		return '2'
	case "H":
		return '3'
	default:
		return '1'
	}
}

func RenderESCpos(layout *Layout, codePage string) ([]byte, error) {
	builder := escpos.NewBuilder()
	builder.Initialize()
	if err := builder.SelectCodePage(codePage); err != nil {
		return nil, err
	}
	for _, operation := range layout.Operations {
		switch operation.Type {
		case "text":
			style := defaultStyle()
			if operation.Style != nil {
				style = *operation.Style
			}
			builder.Alignment(alignmentCode(style.Align))
			builder.Font(fontCode(style.Font))
			builder.Bold(style.Bold)
			builder.Underline(style.Underline)
			builder.Size(style.Width, style.Height)
			builder.TextLine(operation.Text)
			builder.Size(1, 1)
			builder.Font(false)
			builder.Bold(false)
			builder.Underline(false)
			builder.Alignment(0)
		case "qr":
			builder.Alignment(1)
			builder.QRCode(operation.Value, operation.ModuleSize, eccByte(operation.ErrorCorrection))
			builder.Alignment(0)
		case "logo":
			data, err := RasterFromPNG(operation.DataBase64, operation.WidthDots, operation.HeightDots)
			if err != nil {
				return nil, fmt.Errorf("render logo: %w", err)
			}
			builder.Alignment(1)
			builder.RasterImage(operation.WidthDots, operation.HeightDots, data)
			builder.Alignment(0)
		case "feed":
			builder.Feed(operation.Lines)
		case "cut":
			builder.Cut(operation.Mode)
		case "drawer":
			builder.KickDrawer(0, 100, 100)
		default:
			return nil, fmt.Errorf("unknown layout operation %q", operation.Type)
		}
	}
	return builder.Bytes(), nil
}

func alignedLine(text string, columns int, align string) string {
	runes := []rune(text)
	if len(runes) >= columns {
		return string(runes[:columns])
	}
	spaces := columns - len(runes)
	switch align {
	case "center":
		left := spaces / 2
		return strings.Repeat(" ", left) + text + strings.Repeat(" ", spaces-left)
	case "right":
		return strings.Repeat(" ", spaces) + text
	default:
		return text + strings.Repeat(" ", spaces)
	}
}

func RenderPlainText(layout *Layout, ansi bool) ([]byte, error) {
	var buffer bytes.Buffer
	for _, operation := range layout.Operations {
		switch operation.Type {
		case "text":
			align := "left"
			if operation.Style != nil {
				align = operation.Style.Align
			}
			buffer.WriteString(alignedLine(operation.Text, layout.Columns, align))
			buffer.WriteString("\r\n")
		case "qr":
			buffer.WriteString(alignedLine("[QR: "+operation.Value+"]", layout.Columns, "center"))
			buffer.WriteString("\r\n")
		case "feed":
			for i := 0; i < operation.Lines; i++ {
				buffer.WriteString("\r\n")
			}
		case "logo", "cut", "drawer":
		default:
			return nil, fmt.Errorf("unknown layout operation %q", operation.Type)
		}
	}
	if !ansi {
		return buffer.Bytes(), nil
	}
	encoded, _, err := transform.Bytes(encoding.ReplaceUnsupported(charmap.Windows1252.NewEncoder()), buffer.Bytes())
	if err != nil {
		return nil, err
	}
	return encoded, nil
}
