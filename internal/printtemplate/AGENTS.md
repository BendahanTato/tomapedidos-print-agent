# internal/printtemplate

Score rationale: 16 files, 34 exports, the declarative print contract that must stay byte-identical with the web renderer; conformance-critical.

## OVERVIEW
Turns a versioned print-template envelope into a canonical layout, then renders ESC/POS or plain text. This is the Go side of the `tomapedidos.print-template` contract shared with the web app.

## KEY SYMBOLS
- `contract.go` — `SchemaName="tomapedidos.print-template"`, `LayoutName="tomapedidos.print-layout"`, `Version=1`, `Envelope`/`Template`/`Style` structs, strict decode (`DisallowUnknownFields`).
- `layout.go` — `RenderEnvelopeToLayout`, block dispatch (`business_header`, `order_info`, `items`, `totals`, `cash_summary`, `cash_movements`, `text`, `separator`, `spacer`, `qr`, `logo`), `columnLine`, `mergeStyle`.
- `render.go` — `RenderESCpos`, `RenderPlainText`, `alignmentCode`, `fontCode`.
- `resolve.go` — `defaultStyle`, `mergeStyle`.
- `assets.go` — PNG decode for `logo`/`qr` assets.
- `testdata/` — golden envelopes for conformance (kitchen/receipt/voucher/cash_closing at 58/80 mm).

## RENDERING NOTES
- `items` renders qty + name + modifiers + notes; `other_items` is a separate block source.
- `totals` / `order_info` / `cash_summary` use `columnLine` (label left, value right, padded to columns).
- `qr` and `logo` require resolved assets; missing assets are skipped, not fatal.
- Effective columns come from the printer (`chars_per_line`), not the template; `render-layout --columns` overrides.
- CLI parity: `print-agent render-layout --input env.json --columns N` emits the canonical layout the conformance harness diffs.

## CONVENTIONS
- Decoding is STRICT: unknown fields are rejected. Adding a field here REQUIRES the web Zod schema to emit it and the conformance fixtures to cover it.
- `Style.Font` is optional/`omitempty`; absent = standard (ESC/POS Font A), `"compact"` = Font B. Old agents must not receive unexpected keys.
- `business_header` defaults to `align:center` unless the block sets an explicit align.
- Canonical layout JSON is produced by `MarshalCanonicalLayout`; conformance compares TS vs Go byte-for-byte.
- Warnings are non-fatal and collected on the layout; rendering never panics on a bad block.

## ANTI-PATTERNS
- Do NOT add/rename contract fields without updating the web schema + `scripts/qa/print-template-conformance.mjs` (in the WEB repo) and re-running conformance (must stay 5/5).
- Do NOT switch the decoder to lenient mode; strictness is the compatibility guard.
- Do NOT render business_header alignment as hardcoded center; honor explicit style.
- Do NOT hardcode column counts; they are printer-driven and injected at render time.
- Do NOT let a missing asset (qr/logo) fail the whole ticket; skip that block.