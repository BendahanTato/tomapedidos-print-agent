package printer

import "strings"

// DetectType classifies a printer as "usb" (thermal/ESC/POS) or
// "usb-office" (laser/inkjet/plain-text) based on its make-and-model.
func DetectType(makeAndModel string) string {
	m := strings.ToLower(makeAndModel)

	// Strong thermal indicators — model prefixes that are unambiguously thermal
	strongThermal := []string{
		"tm-t", "tm-u", "tm-p", "tm-c", // Epson TM-series (T=thermal, U=impact)
		"tsp", "tp-", // Star Micronics
		"pos-", "pos58", "pos 58", "pos-58", "pos80", "pos 80", "pos-80", "rp-", // Bixolon, Citizen, generic POS
		"80mm", "58mm", "76mm", // Paper width indicates receipt printer
		"netum", "5890", "5890k", "nt-5890", // Netum thermal models
		"zjiang", "xprinter", "munbyn", "hoin", "rongta", "gprinter", "vlink", "radall", "ziwell", "milestone", // Thermal manufacturers
	}
	for _, kw := range strongThermal {
		if strings.Contains(m, kw) {
			return "usb"
		}
	}

	// Weak thermal indicators — brand names that MAKE thermal printers
	// but also make office printers. Only match if combined with a
	// thermal model indicator.
	weakThermal := []string{
		"epson", "star", "bixolon", "citizen", "zeworth", "npc", "gainscha",
		"netum", "zjiang", "xprinter", "munbyn", "hoin", "rongta", "gprinter", "vlink",
	}
	for _, brand := range weakThermal {
		if strings.Contains(m, brand) {
			// Brand matches — but is it a thermal model?
			// Check for receipt/thermal hints
			thermalHints := []string{"receipt", "thermal", "pos", "printer", "tm-", "tsp", "ticket", "58", "80"}
			for _, hint := range thermalHints {
				if strings.Contains(m, hint) {
					return "usb"
				}
			}
		}
	}

	// Windows v4 / XPS / virtual / host-based inkjet drivers reject RAW/TEXT
	// datatypes in StartDocPrinterW and require GDI (usb-gdi).
	gdiDrivers := []string{
		"v4", "class driver", "esc/p-r", "print to pdf", "xps document writer", "onenote", "fax",
	}
	for _, kw := range gdiDrivers {
		if strings.Contains(m, kw) {
			return "usb-gdi"
		}
	}

	// Default to office (plain text) — safer for legacy laser/dot-matrix
	return "usb-office"
}
