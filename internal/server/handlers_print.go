package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/tomapedidos/print-agent/internal/escpos"
	"github.com/tomapedidos/print-agent/internal/printer"
	"github.com/tomapedidos/print-agent/internal/printtemplate"
	"github.com/tomapedidos/print-agent/internal/queue"
)

// PrintJob is the payload the browser sends to POST /print (one job) or
// POST /print/batch (multiple jobs). The same struct is used in both
// endpoints; /print/batch wraps a slice.
type PrintJob struct {
	JobID     string          `json:"job_id,omitempty"`
	PrinterID string          `json:"printer_id"`
	Template  string          `json:"template,omitempty"` // "kitchen" | "cash" | "receipt"
	Header    PrintHeader     `json:"header"`
	Items     []PrintItem     `json:"items"`
	Footer    string          `json:"footer,omitempty"`
	QRCode    string          `json:"qr_code,omitempty"`
	Options   PrintOpts       `json:"options,omitempty"`
	Render    json.RawMessage `json:"render,omitempty"`
}

// PrintHeader mirrors escpos.Header. Kept separate so the JSON contract
// is decoupled from the renderer and can grow new fields without
// breaking the printer package.
type PrintHeader struct {
	OrderNumber     int    `json:"order_number"`
	CustomerName    string `json:"customer_name,omitempty"`
	CustomerPhone   string `json:"customer_phone,omitempty"`
	CustomerAddress string `json:"customer_address,omitempty"`
	DeliveryType    string `json:"delivery_type,omitempty"`
	PaymentMethod   string `json:"payment_method,omitempty"`
	CreatedAt       string `json:"created_at"` // RFC3339, optional
	LogoURL         string `json:"logo_url,omitempty"`
	Notes           string `json:"notes,omitempty"`
	BusinessName    string `json:"business_name,omitempty"`
	LegalName       string `json:"legal_name,omitempty"`
	TaxID           string `json:"tax_id,omitempty"`
	Phone           string `json:"phone,omitempty"`
}

// PrintItem mirrors escpos.Item. UnitPrice/Subtotal are reserved for the
// future "cash" template.
type PrintItem struct {
	Qty       int      `json:"qty"`
	Name      string   `json:"name"`
	Modifiers []string `json:"modifiers,omitempty"`
	Notes     string   `json:"notes,omitempty"`
	UnitPrice float64  `json:"unit_price,omitempty"`
	Subtotal  float64  `json:"subtotal,omitempty"`
}

// PrintOpts controls trailing behavior (cut, kick, copies, feed).
type PrintOpts struct {
	Cut             string `json:"cut,omitempty"` // partial | full | none
	OpenCashDrawer  bool   `json:"open_cash_drawer,omitempty"`
	Copies          int    `json:"copies,omitempty"`
	FeedLinesBefore int    `json:"feed_lines_before,omitempty"`
}

// BatchRequest is the body of POST /print/batch.
type BatchRequest struct {
	Jobs []PrintJob `json:"jobs"`
}

// BatchResponse mirrors the slice the SaaS side expects.
type BatchResponse struct {
	Jobs []JobRef `json:"jobs"`
}

// JobRef is the per-job slice of a batch response.
type JobRef struct {
	JobID            string   `json:"job_id"`
	PrinterID        string   `json:"printer_id"`
	Status           string   `json:"status"`
	Bytes            int      `json:"bytes,omitempty"`
	RenderMode       string   `json:"render_mode,omitempty"`
	TemplateID       string   `json:"template_id,omitempty"`
	TemplateRevision int      `json:"template_revision,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

// SingleResponse is the body of POST /print (single job).
type SingleResponse struct {
	JobID            string   `json:"job_id"`
	PrinterID        string   `json:"printer_id"`
	Status           string   `json:"status"`
	Bytes            int      `json:"bytes"`
	RenderMode       string   `json:"render_mode,omitempty"`
	TemplateID       string   `json:"template_id,omitempty"`
	TemplateRevision int      `json:"template_revision,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

type renderMetadata struct {
	mode             string
	templateID       string
	templateRevision int
	warnings         []string
}

type submittedJob struct {
	job      *queue.Job
	metadata renderMetadata
}

// printHandler accepts a single job and enqueues it.
func printHandler(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req PrintJob
		if !decodeJSON(w, r, d.Log, &req) {
			return
		}
		result, err := submitJob(d, req)
		if err != nil {
			if errors.Is(err, queue.ErrDuplicate) {
				writeJSON(w, http.StatusAccepted, SingleResponse{
					JobID:     req.JobID,
					PrinterID: req.PrinterID,
					Status:    "duplicate",
				})
				return
			}
			if errors.Is(err, errPrinterNotFound{}) || IsNotFound(err) {
				writeError(w, http.StatusNotFound, "printer_not_found", err.Error())
				return
			}
			if errors.Is(err, escpos.ErrEmptyPayload) {
				writeError(w, http.StatusBadRequest, "empty_payload", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, SingleResponse{
			JobID:            result.job.ID,
			PrinterID:        result.job.PrinterID,
			Status:           string(result.job.Status),
			Bytes:            result.job.Bytes,
			RenderMode:       result.metadata.mode,
			TemplateID:       result.metadata.templateID,
			TemplateRevision: result.metadata.templateRevision,
			Warnings:         result.metadata.warnings,
		})
	}
}

// printBatchHandler accepts multiple jobs, renders each one and enqueues
// them. A single printer_not_found error fails the whole request with
// 404; an empty payload per job skips that job (status printed in the
// response so the caller can retry).
func printBatchHandler(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req BatchRequest
		if !decodeJSON(w, r, d.Log, &req) {
			return
		}
		resp := BatchResponse{Jobs: make([]JobRef, 0, len(req.Jobs))}
		for _, j := range req.Jobs {
			result, err := submitJob(d, j)
			if err != nil {
				if errors.Is(err, queue.ErrDuplicate) {
					resp.Jobs = append(resp.Jobs, JobRef{
						JobID:     j.JobID,
						PrinterID: j.PrinterID,
						Status:    "duplicate",
					})
					continue
				}
				if errors.Is(err, errPrinterNotFound{}) || IsNotFound(err) {
					writeError(w, http.StatusNotFound, "printer_not_found", err.Error())
					return
				}
				if errors.Is(err, escpos.ErrEmptyPayload) {
					// Skip empty jobs but still acknowledge so the caller
					// can move on.
					resp.Jobs = append(resp.Jobs, JobRef{
						JobID:     j.JobID,
						PrinterID: j.PrinterID,
						Status:    "skipped_empty",
					})
					continue
				}
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			resp.Jobs = append(resp.Jobs, JobRef{
				JobID:            result.job.ID,
				PrinterID:        result.job.PrinterID,
				Status:           string(result.job.Status),
				Bytes:            result.job.Bytes,
				RenderMode:       result.metadata.mode,
				TemplateID:       result.metadata.templateID,
				TemplateRevision: result.metadata.templateRevision,
				Warnings:         result.metadata.warnings,
			})
		}
		writeJSON(w, http.StatusAccepted, resp)
	}
}

// submitJob renders the ESC/POS bytes and pushes the job onto the queue.
// The actual write to the physical printer is performed asynchronously
// by the worker pool.
func submitJob(d Deps, req PrintJob) (*submittedJob, error) {
	info, ok := d.Registry.Get(req.PrinterID)
	if !ok {
		return nil, errPrinterNotFound{ID: req.PrinterID}
	}
	if len(req.Items) == 0 {
		return nil, escpos.ErrEmptyPayload
	}
	rendered, err := renderToBytes(info, req)
	if err != nil {
		return nil, err
	}
	preview := renderPreview(req)
	job, err := d.Queue.Submit(req.PrinterID, req.JobID, rendered.payload, preview)
	if err != nil {
		if job == nil {
			return nil, queue.ErrDuplicate
		}
		return &submittedJob{job: job, metadata: rendered.metadata}, nil
	}
	return &submittedJob{job: job, metadata: rendered.metadata}, nil
}

type renderedPayload struct {
	payload  []byte
	metadata renderMetadata
}

func repeatPayload(payload []byte, copies int) []byte {
	if copies <= 1 {
		return payload
	}
	out := make([]byte, 0, len(payload)*copies)
	for i := 0; i < copies; i++ {
		out = append(out, payload...)
	}
	return out
}

func effectiveChars(info printer.Info) int {
	if info.CharsPerLine > 0 {
		return info.CharsPerLine
	}
	return 42
}

func effectiveCodePage(info printer.Info) string {
	if info.CodePage != "" {
		return info.CodePage
	}
	return "cp850"
}

func renderToBytes(info printer.Info, req PrintJob) (*renderedPayload, error) {
	chars := effectiveChars(info)
	dots := info.PrintableWidthDots
	if dots <= 0 {
		dots = chars * 12
	}
	if len(req.Render) > 0 {
		envelope, envelopeErr := printtemplate.ParseEnvelope(req.Render)
		if envelopeErr == nil {
			layout, layoutErr := printtemplate.BuildLayout(envelope, chars, dots)
			if layoutErr == nil {
				var payload []byte
				var renderErr error
				if info.Type == "usb-office" || info.Type == "usb-gdi" {
					payload, renderErr = printtemplate.RenderPlainText(layout, info.Type == "usb-office")
				} else {
					payload, renderErr = printtemplate.RenderESCpos(layout, effectiveCodePage(info))
				}
				if renderErr == nil {
					return &renderedPayload{
						payload: repeatPayload(payload, req.Options.Copies),
						metadata: renderMetadata{
							mode:             "declarative_v1",
							templateID:       envelope.Template.ID,
							templateRevision: envelope.Template.Revision,
							warnings:         layout.Warnings,
						},
					}, nil
				}
				envelopeErr = renderErr
			} else {
				envelopeErr = layoutErr
			}
		}
		fallback, fallbackErr := renderLegacy(info, req)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		fallback.metadata.mode = "legacy_fallback"
		fallback.metadata.warnings = append(fallback.metadata.warnings, "declarative_render_failed: "+envelopeErr.Error())
		return fallback, nil
	}
	return renderLegacy(info, req)
}

func renderLegacy(info printer.Info, req PrintJob) (*renderedPayload, error) {
	var payload []byte
	var err error
	if info.Type == "usb-office" || info.Type == "usb-gdi" {
		payload, err = renderOfficePlainText(req, info.Type)
	} else {
		payload, err = renderLegacyESCpos(info, req)
	}
	if err != nil {
		return nil, err
	}
	return &renderedPayload{
		payload:  repeatPayload(payload, req.Options.Copies),
		metadata: renderMetadata{mode: "legacy", warnings: []string{}},
	}, nil
}

func renderLegacyESCpos(info printer.Info, req PrintJob) ([]byte, error) {
	codePage := effectiveCodePage(info)
	chars := effectiveChars(info)
	header := escpos.Header{
		OrderNumber:   req.Header.OrderNumber,
		CustomerName:  req.Header.CustomerName,
		CustomerPhone: req.Header.CustomerPhone,
		Address:       req.Header.CustomerAddress,
		DeliveryType:  req.Header.DeliveryType,
		PaymentMethod: req.Header.PaymentMethod,
		CreatedAt:     parseTime(req.Header.CreatedAt),
		BusinessName:  req.Header.BusinessName,
		LegalName:     req.Header.LegalName,
		TaxID:         req.Header.TaxID,
		Phone:         req.Header.Phone,
		Notes:         req.Header.Notes,
	}
	items := make([]escpos.Item, 0, len(req.Items))
	for _, it := range req.Items {
		items = append(items, escpos.Item{
			Qty:       it.Qty,
			Name:      it.Name,
			Modifiers: it.Modifiers,
			Notes:     it.Notes,
			UnitPrice: it.UnitPrice,
			Subtotal:  it.Subtotal,
		})
	}
	cut := firstNonEmpty(req.Options.Cut, info.Cut, "partial")
	opts := escpos.Options{
		Cut:              cut,
		OpenCashDrawer:   req.Options.OpenCashDrawer,
		Copies:           1,
		FeedLinesBefore:  req.Options.FeedLinesBefore,
		ItemDoubleHeight: info.ItemDoubleHeight,
		Footer:           req.Footer,
		QRCode:           req.QRCode,
	}
	return escpos.RenderTemplate(req.Template, codePage, chars, header, items, opts)
}

func renderOfficePlainText(req PrintJob, printerType string) ([]byte, error) {
	header := escpos.Header{
		OrderNumber:   req.Header.OrderNumber,
		CustomerName:  req.Header.CustomerName,
		CustomerPhone: req.Header.CustomerPhone,
		Address:       req.Header.CustomerAddress,
		DeliveryType:  req.Header.DeliveryType,
		PaymentMethod: req.Header.PaymentMethod,
		CreatedAt:     parseTime(req.Header.CreatedAt),
		BusinessName:  req.Header.BusinessName,
		LegalName:     req.Header.LegalName,
		TaxID:         req.Header.TaxID,
		Phone:         req.Header.Phone,
		Notes:         req.Header.Notes,
	}
	items := make([]escpos.Item, 0, len(req.Items))
	for _, it := range req.Items {
		items = append(items, escpos.Item{
			Qty:       it.Qty,
			Name:      it.Name,
			Modifiers: it.Modifiers,
			Notes:     it.Notes,
			UnitPrice: it.UnitPrice,
			Subtotal:  it.Subtotal,
		})
	}
	opts := escpos.Options{
		Copies:     1,
		EncodeANSI: printerType == "usb-office",
		Footer:     req.Footer,
		QRCode:     req.QRCode,
	}
	if req.Template == "receipt" || req.Template == "cash" {
		return escpos.RenderReceiptPlainText(header, items, opts)
	}
	return escpos.RenderKitchenPlainText(header, items, opts)
}

// renderPreview produces a plain-text representation of the ticket for
// display in the web panel jobs view.
func renderPreview(req PrintJob) string {
	if len(req.Render) > 0 {
		layout, err := printtemplate.RenderEnvelopeToLayout(req.Render, 42, 504)
		if err == nil {
			plain, plainErr := printtemplate.RenderPlainText(layout, false)
			if plainErr == nil {
				return string(plain)
			}
		}
	}
	header := escpos.Header{
		OrderNumber:   req.Header.OrderNumber,
		CustomerName:  req.Header.CustomerName,
		CustomerPhone: req.Header.CustomerPhone,
		Address:       req.Header.CustomerAddress,
		DeliveryType:  req.Header.DeliveryType,
		PaymentMethod: req.Header.PaymentMethod,
		CreatedAt:     parseTime(req.Header.CreatedAt),
	}
	items := make([]escpos.Item, 0, len(req.Items))
	for _, it := range req.Items {
		items = append(items, escpos.Item{
			Qty:       it.Qty,
			Name:      it.Name,
			Modifiers: it.Modifiers,
			Notes:     it.Notes,
		})
	}
	opts := escpos.Options{Copies: 1}
	b, err := escpos.RenderKitchenPlainText(header, items, opts)
	if err != nil {
		return ""
	}
	return string(b)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
