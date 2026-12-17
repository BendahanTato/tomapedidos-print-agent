package printtemplate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	SchemaName = "tomapedidos.print-template"
	LayoutName = "tomapedidos.print-layout"
	Version    = 1
)

var ErrInvalidEnvelope = errors.New("invalid declarative print template")

type Style struct {
	Align     string `json:"align"`
	Bold      bool   `json:"bold"`
	Underline bool   `json:"underline"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	// Font is optional and backward compatible: "compact" selects ESC/POS
	// Font B; empty or "standard" selects Font A. Older agents reject unknown
	// fields, so the web editor only emits this key for non-standard fonts.
	Font string `json:"font,omitempty"`
}

type When struct {
	Path  string `json:"path"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
}

type TemplateOptions struct {
	Cut             string `json:"cut"`
	FeedLinesBefore int    `json:"feed_lines_before"`
	OpenCashDrawer  bool   `json:"open_cash_drawer"`
}

type Document struct {
	Schema   string          `json:"schema"`
	Version  int             `json:"version"`
	ID       string          `json:"id"`
	Revision int             `json:"revision"`
	Kind     string          `json:"kind"`
	Name     string          `json:"name"`
	Paper    Paper           `json:"paper"`
	Blocks   json.RawMessage `json:"blocks"`
	Options  TemplateOptions `json:"options"`
}

type Paper struct {
	WidthMM int `json:"width_mm"`
}

type Asset struct {
	MimeType   string `json:"mime_type"`
	DataBase64 string `json:"data_base64"`
	SHA256     string `json:"sha256"`
	WidthPX    int    `json:"width_px"`
	HeightPX   int    `json:"height_px"`
}

type Item struct {
	Quantity  int      `json:"quantity"`
	Name      string   `json:"name"`
	Modifiers []string `json:"modifiers"`
	Notes     string   `json:"notes"`
	UnitPrice float64  `json:"unit_price"`
	Subtotal  float64  `json:"subtotal"`
}

type CashMovement struct {
	CreatedAt     string  `json:"created_at"`
	Type          string  `json:"type"`
	Amount        float64 `json:"amount"`
	PaymentMethod *string `json:"payment_method,omitempty"`
	Notes         *string `json:"notes,omitempty"`
	OrderNumber   *int    `json:"order_number,omitempty"`
}

type Data struct {
	Business     Business       `json:"business"`
	Branch       Branch         `json:"branch"`
	Order        Order          `json:"order"`
	Customer     Customer       `json:"customer"`
	Items        []Item         `json:"items"`
	OtherItems   []Item         `json:"other_items"`
	Totals       Totals         `json:"totals"`
	Payment      Payment        `json:"payment"`
	CashSession  CashSession    `json:"cash_session"`
	CashMovement []CashMovement `json:"cash_movements"`
	Tracking     Tracking       `json:"tracking"`
}

type Business struct {
	Name      string `json:"name"`
	LegalName string `json:"legal_name"`
	TaxID     string `json:"tax_id"`
	Address   string `json:"address"`
	Phone     string `json:"phone"`
}

type Branch struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Phone   string `json:"phone"`
}

type Order struct {
	ID             string `json:"id"`
	Number         int    `json:"number"`
	CreatedAt      string `json:"created_at"`
	DeliveryMethod string `json:"delivery_method"`
	Notes          string `json:"notes"`
	PaymentMethod  string `json:"payment_method"`
}

type Customer struct {
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	Address string `json:"address"`
}

type Totals struct {
	Subtotal    float64 `json:"subtotal"`
	DeliveryFee float64 `json:"delivery_fee"`
	Discount    float64 `json:"discount"`
	Total       float64 `json:"total"`
}

type Payment struct {
	ID     string  `json:"id"`
	Method string  `json:"method"`
	Status string  `json:"status"`
	Amount float64 `json:"amount"`
	PaidAt string  `json:"paid_at"`
}

type CashSession struct {
	ID             string  `json:"id"`
	OpenedAt       string  `json:"opened_at"`
	ClosedAt       string  `json:"closed_at"`
	OpeningAmount  float64 `json:"opening_amount"`
	ExpectedAmount float64 `json:"expected_amount"`
	ActualAmount   float64 `json:"actual_amount"`
	Difference     float64 `json:"difference"`
	Notes          string  `json:"notes"`
}

type Tracking struct {
	URL string `json:"url"`
}

type RenderEnvelope struct {
	Schema   string           `json:"schema"`
	Version  int              `json:"version"`
	Template Document         `json:"template"`
	Data     Data             `json:"data"`
	Assets   map[string]Asset `json:"assets"`
}

type Operation struct {
	Type            string `json:"type"`
	Text            string `json:"text,omitempty"`
	Style           *Style `json:"style,omitempty"`
	Value           string `json:"value,omitempty"`
	ModuleSize      int    `json:"module_size,omitempty"`
	ErrorCorrection string `json:"error_correction,omitempty"`
	Asset           string `json:"asset,omitempty"`
	DataBase64      string `json:"data_base64,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	WidthDots       int    `json:"width_dots,omitempty"`
	HeightDots      int    `json:"height_dots,omitempty"`
	Lines           int    `json:"lines,omitempty"`
	Mode            string `json:"mode,omitempty"`
}

type Layout struct {
	Schema     string      `json:"schema"`
	Version    int         `json:"version"`
	Columns    int         `json:"columns"`
	Operations []Operation `json:"operations"`
	Warnings   []string    `json:"warnings"`
}

func ParseEnvelope(input []byte) (*RenderEnvelope, error) {
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	var envelope RenderEnvelope
	if err := dec.Decode(&envelope); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if envelope.Schema != SchemaName || envelope.Version != Version {
		return nil, fmt.Errorf("%w: unsupported schema version", ErrInvalidEnvelope)
	}
	if envelope.Template.Schema != SchemaName || envelope.Template.Version != Version {
		return nil, fmt.Errorf("%w: unsupported template version", ErrInvalidEnvelope)
	}
	if len(envelope.Template.Blocks) == 0 {
		return nil, fmt.Errorf("%w: empty blocks", ErrInvalidEnvelope)
	}
	return &envelope, nil
}

func MarshalCanonicalLayout(layout *Layout) ([]byte, error) {
	data, err := json.Marshal(layout)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
