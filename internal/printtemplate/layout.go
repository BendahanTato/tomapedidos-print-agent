package printtemplate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type baseBlock struct {
	ID      string `json:"id"`
	Enabled *bool  `json:"enabled,omitempty"`
	When    *When  `json:"when,omitempty"`
	Style   *Style `json:"style,omitempty"`
}

func (b baseBlock) enabled() bool { return b.Enabled == nil || *b.Enabled }
func (b baseBlock) style() Style {
	if b.Style == nil {
		return defaultStyle()
	}
	style := *b.Style
	if style.Align == "" {
		style.Align = "left"
	}
	if style.Width == 0 {
		style.Width = 1
	}
	if style.Height == 0 {
		style.Height = 1
	}
	return style
}

type row struct {
	Field string `json:"field"`
	Label string `json:"label"`
	When  *When  `json:"when,omitempty"`
	Style *Style `json:"style,omitempty"`
}

type businessHeaderBlock struct {
	baseBlock
	Type   string   `json:"type"`
	Fields []string `json:"fields"`
}
type orderInfoBlock struct {
	baseBlock
	Type string `json:"type"`
	Rows []row  `json:"rows"`
}
type itemsBlock struct {
	baseBlock
	Type          string `json:"type"`
	Source        string `json:"source,omitempty"`
	ShowQuantity  *bool  `json:"show_quantity,omitempty"`
	ShowModifiers *bool  `json:"show_modifiers,omitempty"`
	ShowNotes     *bool  `json:"show_notes,omitempty"`
	ShowUnitPrice *bool  `json:"show_unit_price,omitempty"`
	ShowLineTotal *bool  `json:"show_line_total,omitempty"`
}
type totalsBlock struct {
	baseBlock
	Type string `json:"type"`
	Rows []row  `json:"rows"`
}
type cashSummaryBlock struct {
	baseBlock
	Type string `json:"type"`
	Rows []row  `json:"rows"`
}
type cashMovementsBlock struct {
	baseBlock
	Type    string `json:"type"`
	MaxRows int    `json:"max_rows,omitempty"`
}
type textBlock struct {
	baseBlock
	Type    string `json:"type"`
	Content string `json:"content"`
}
type separatorBlock struct {
	baseBlock
	Type      string `json:"type"`
	Character string `json:"character,omitempty"`
}
type spacerBlock struct {
	baseBlock
	Type  string `json:"type"`
	Lines int    `json:"lines,omitempty"`
}
type logoBlock struct {
	baseBlock
	Type            string `json:"type"`
	Source          string `json:"source"`
	MaxWidthPercent int    `json:"max_width_percent,omitempty"`
}
type qrBlock struct {
	baseBlock
	Type            string `json:"type"`
	Source          string `json:"source,omitempty"`
	ErrorCorrection string `json:"error_correction,omitempty"`
	ModuleSize      int    `json:"module_size,omitempty"`
}

func strictDecode(raw []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(target)
}

func decodeBlocks(raw json.RawMessage) ([]any, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if len(items) < 1 || len(items) > 50 {
		return nil, fmt.Errorf("%w: block count", ErrInvalidEnvelope)
	}
	blocks := make([]any, 0, len(items))
	for _, item := range items {
		var header struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(item, &header); err != nil {
			return nil, err
		}
		switch header.Type {
		case "business_header":
			var block businessHeaderBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			blocks = append(blocks, &block)
		case "order_info":
			var block orderInfoBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			blocks = append(blocks, &block)
		case "items":
			var block itemsBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			if block.Source == "" {
				block.Source = "matched"
			}
			blocks = append(blocks, &block)
		case "totals":
			var block totalsBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			blocks = append(blocks, &block)
		case "cash_summary":
			var block cashSummaryBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			blocks = append(blocks, &block)
		case "cash_movements":
			var block cashMovementsBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			if block.MaxRows == 0 {
				block.MaxRows = 20
			}
			blocks = append(blocks, &block)
		case "text":
			var block textBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			blocks = append(blocks, &block)
		case "separator":
			var block separatorBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			if block.Character == "" {
				block.Character = "-"
			}
			blocks = append(blocks, &block)
		case "spacer":
			var block spacerBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			if block.Lines == 0 {
				block.Lines = 1
			}
			blocks = append(blocks, &block)
		case "logo":
			var block logoBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			if block.MaxWidthPercent == 0 {
				block.MaxWidthPercent = 60
			}
			blocks = append(blocks, &block)
		case "qr":
			var block qrBlock
			if err := strictDecode(item, &block); err != nil {
				return nil, err
			}
			if block.Source == "" {
				block.Source = "tracking.url"
			}
			if block.ErrorCorrection == "" {
				block.ErrorCorrection = "M"
			}
			if block.ModuleSize == 0 {
				block.ModuleSize = 5
			}
			blocks = append(blocks, &block)
		default:
			return nil, fmt.Errorf("%w: unknown block %q", ErrInvalidEnvelope, header.Type)
		}
	}
	return blocks, nil
}

type layoutBuilder struct {
	columns            int
	printableWidthDots int
	operations         []Operation
	warnings           []string
}

func (b *layoutBuilder) text(text string, style Style) {
	for _, line := range wrapText(text, b.columns, style.Width) {
		if line != "" {
			styleCopy := style
			b.operations = append(b.operations, Operation{Type: "text", Text: line, Style: &styleCopy})
		}
	}
}
func (b *layoutBuilder) columnLine(left string, right string, style Style) {
	b.text(formatColumns(left, right, b.columns), style)
}
func (b *layoutBuilder) feed(lines int) {
	if lines > 0 {
		b.operations = append(b.operations, Operation{Type: "feed", Lines: lines})
	}
}
func (b *layoutBuilder) warning(message string) {
	for _, existing := range b.warnings {
		if existing == message {
			return
		}
	}
	b.warnings = append(b.warnings, message)
}

func boolValue(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

func itemRaw(value any) string {
	return formatValue("", value)
}

func blockStyle(base baseBlock, rowStyle *Style) Style {
	style := base.style()
	if rowStyle != nil {
		overrideStyle := mergeStyle(style, rowStyle)
		if overrideStyle.Align == "" {
			overrideStyle.Align = style.Align
		}
		if overrideStyle.Width == 0 {
			overrideStyle.Width = style.Width
		}
		if overrideStyle.Height == 0 {
			overrideStyle.Height = style.Height
		}
		return overrideStyle
	}
	return style
}

func renderAnyBlock(block any, envelope *RenderEnvelope, out *layoutBuilder) error {
	switch typed := block.(type) {
	case *businessHeaderBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		style := typed.style()
		align := "center"
		if typed.Style != nil && typed.Style.Align != "" {
			align = typed.Style.Align
		}
		for _, field := range typed.Fields {
			value, ok := getVariable(envelope.Data, "business."+field)
			if !ok || value == nil || value == "" {
				continue
			}
			lineStyle := style
			lineStyle.Align = align
			lineStyle.Bold = field == "name" || style.Bold
			out.text(formatValue(field, value), lineStyle)
		}
	case *orderInfoBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		for _, item := range typed.Rows {
			if !whenMatches(item.When, envelope.Data) {
				continue
			}
			path := orderFieldPath(item.Field)
			if path == "" {
				continue
			}
			value, ok := getVariable(envelope.Data, path)
			if !ok || value == nil || value == "" {
				continue
			}
			out.columnLine(item.Label+":", formatValue(item.Field, value), typed.style())
		}
	case *itemsBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		items := envelope.Data.Items
		if typed.Source == "other" {
			items = envelope.Data.OtherItems
		}
		style := typed.style()
		for _, item := range items {
			qty := ""
			if boolValue(typed.ShowQuantity, true) {
				qty = fmt.Sprintf("%dx ", item.Quantity)
			}
			price := ""
			if boolValue(typed.ShowLineTotal, false) {
				price = formatMoney(item.Subtotal)
			}
			line := qty + item.Name
			if price != "" {
				line = formatColumns(qty+item.Name, price, out.columns)
			}
			lineStyle := style
			lineStyle.Bold = true
			out.text(line, lineStyle)
			if boolValue(typed.ShowUnitPrice, false) {
				out.text("  "+formatMoney(item.UnitPrice), style)
			}
			if boolValue(typed.ShowModifiers, true) {
				for _, modifier := range item.Modifiers {
					out.text("  - "+modifier, style)
				}
			}
			if boolValue(typed.ShowNotes, true) && item.Notes != "" {
				out.text("  OBS: "+item.Notes, style)
			}
		}
	case *totalsBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		for _, item := range typed.Rows {
			if !whenMatches(item.When, envelope.Data) {
				continue
			}
			var value any
			var ok bool
			if item.Field == "payment_method" {
				value, ok = getVariable(envelope.Data, "order.payment_method")
			} else {
				value, ok = getVariable(envelope.Data, "totals."+item.Field)
			}
			if !ok || value == nil || value == "" {
				continue
			}
			out.columnLine(item.Label+":", formatValue(item.Field, value), blockStyle(typed.baseBlock, item.Style))
		}
	case *cashSummaryBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		for _, item := range typed.Rows {
			if !whenMatches(item.When, envelope.Data) {
				continue
			}
			value, ok := getVariable(envelope.Data, "cash_session."+item.Field)
			if !ok || value == nil || value == "" {
				continue
			}
			out.columnLine(item.Label+":", formatValue(item.Field, value), typed.style())
		}
	case *cashMovementsBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		for i, movement := range envelope.Data.CashMovement {
			if i >= typed.MaxRows {
				break
			}
			out.columnLine(movement.Type+":", formatMoney(movement.Amount), typed.style())
			if movement.Notes != nil && *movement.Notes != "" {
				out.text("  "+*movement.Notes, typed.style())
			}
		}
	case *textBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		content := strings.TrimSpace(substituteVariables(typed.Content, envelope.Data))
		if content != "" {
			out.text(content, typed.style())
		}
	case *separatorBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		out.text(strings.Repeat(typed.Character, out.columns), typed.style())
	case *spacerBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		out.feed(typed.Lines)
	case *logoBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		asset, ok := envelope.Assets[typed.Source]
		if !ok {
			out.warning("logo asset " + typed.Source + " is missing")
			return nil
		}
		target := out.printableWidthDots * typed.MaxWidthPercent / 100 / 8 * 8
		if target <= 0 {
			out.warning("logo printable width is not configured")
			return nil
		}
		height := target * asset.HeightPX / asset.WidthPX / 8 * 8
		if height < 8 {
			height = 8
		}
		out.operations = append(out.operations, Operation{Type: "logo", Asset: typed.Source, DataBase64: asset.DataBase64, SHA256: asset.SHA256, WidthDots: target, HeightDots: height})
	case *qrBlock:
		if !typed.enabled() || !whenMatches(typed.When, envelope.Data) {
			return nil
		}
		value, ok := getVariable(envelope.Data, typed.Source)
		if !ok || value == nil || value == "" {
			return nil
		}
		out.operations = append(out.operations, Operation{Type: "qr", Value: fmtAny(value), ModuleSize: typed.ModuleSize, ErrorCorrection: typed.ErrorCorrection})
	default:
		return fmt.Errorf("%w: unrenderable block", ErrInvalidEnvelope)
	}
	return nil
}

func orderFieldPath(field string) string {
	switch field {
	case "number":
		return "order.number"
	case "created_at":
		return "order.created_at"
	case "delivery_method":
		return "order.delivery_method"
	case "notes":
		return "order.notes"
	case "payment_method":
		return "order.payment_method"
	case "customer_name":
		return "customer.name"
	case "customer_phone":
		return "customer.phone"
	case "customer_address":
		return "customer.address"
	default:
		return ""
	}
}

func BuildLayout(envelope *RenderEnvelope, columns int, printableWidthDots int) (*Layout, error) {
	if columns <= 0 {
		if envelope.Template.Paper.WidthMM == 58 {
			columns = 32
		} else {
			columns = 42
		}
	}
	if printableWidthDots <= 0 {
		printableWidthDots = columns * 12
	}
	blocks, err := decodeBlocks(envelope.Template.Blocks)
	if err != nil {
		return nil, err
	}
	out := &layoutBuilder{columns: columns, printableWidthDots: printableWidthDots, operations: make([]Operation, 0), warnings: make([]string, 0)}
	for _, block := range blocks {
		if err := renderAnyBlock(block, envelope, out); err != nil {
			return nil, err
		}
	}
	if envelope.Template.Options.OpenCashDrawer {
		out.operations = append(out.operations, Operation{Type: "drawer"})
	}
	out.feed(envelope.Template.Options.FeedLinesBefore)
	cut := envelope.Template.Options.Cut
	if cut == "" {
		cut = "partial"
	}
	out.operations = append(out.operations, Operation{Type: "cut", Mode: cut})
	return &Layout{Schema: LayoutName, Version: Version, Columns: columns, Operations: out.operations, Warnings: out.warnings}, nil
}

func RenderEnvelopeToLayout(input []byte, columns int, printableWidthDots int) (*Layout, error) {
	envelope, err := ParseEnvelope(input)
	if err != nil {
		return nil, err
	}
	return BuildLayout(envelope, columns, printableWidthDots)
}
