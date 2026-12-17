# internal/escpos

Score rationale: smallest package by file count but holds the largest file (`templates.go`, 726 LOC) and is the lowest-level, correctness-critical byte layer.

## OVERVIEW
Fluent builder that emits raw ESC/POS bytes (init, alignment, bold, underline, font, size, code pages, cut, cash-drawer kick) plus legacy Go-template ticket renderers.

## KEY SYMBOLS
- `escpos.go` — `Builder` with chained methods: `Alignment`, `Bold`, `Underline`, `Font(compact bool)` (ESC M: 0=Font A, 1=Font B), `Size(width,height)` (GS !), `DoubleSize`, `TextLine`, `Cut`, `Kick`, code-page selection.
- `templates.go` — legacy ticket templates (caja/cocina/pizzeria/default) that write directly through the Builder.

## BUILDER SURFACE
- Layout/state: `Init`, `Alignment`, `Bold`, `Underline`, `Font(compact)`, `Size(w,h)`, `DoubleSize`.
- Content: `TextLine`, `Text`, code-page selection (CP850/CP1252/etc.).
- Hardware: `Cut` (partial/full), `Kick` (cash drawer), feed.
- Every method returns the Builder for chaining; the payload is flushed by the printer transport.

## CONVENTIONS
- Builder is a byte accumulator; callers reset style state (size/bold/underline/align/font) after each styled run.
- Code pages are explicit (CP850/CP1252/etc.); text is encoded to the selected code page, never raw UTF-8.
- `Font` was added as an additive option; `render.go` sets it before each text run and resets to Font A after.
- `Size` uses GS ! with independent width/height multipliers (1..4 in the current contract).
- Code page must be selected before text when the ticket uses accents; default assumes the printer's native page.

## ANTI-PATTERNS
- NEVER fall back to raw UTF-8 — it corrupts ESC/POS output (explicit rule in `escpos.go`).
- Do NOT emit a styled run without resetting the style afterward; state leaks across lines.
- Do NOT assume every thermal model supports Font B; Font A is the universal fallback.
- Do NOT bypass the Builder to hand-roll ESC/POS byte sequences elsewhere.
- Do NOT select a code page after emitting text; it must precede the encoded run.
- Do NOT emit `Kick`/`Cut` mid-ticket unless the template explicitly requests it.