//go:build !windows

package printer

import "testing"

func TestParseCUPSPrinterStatus(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		wantErr bool
	}{
		{
			name:    "idle and none",
			out:     "copies=1 printer-info='Brother HL-L2360D series' printer-is-accepting-jobs=true printer-state=3 printer-state-reasons=none",
			wantErr: false,
		},
		{
			name:    "idle with non-fatal warnings",
			out:     "printer-is-accepting-jobs=true printer-state=3 printer-state-reasons=opc-life-over-warning,toner-low-warning",
			wantErr: false,
		},
		{
			name:    "offline-report among reasons",
			out:     "printer-is-accepting-jobs=true printer-state=3 printer-state-reasons=opc-life-over-warning,offline-report",
			wantErr: true,
		},
		{
			name:    "offline",
			out:     "printer-is-accepting-jobs=true printer-state=3 printer-state-reasons=offline",
			wantErr: true,
		},
		{
			name:    "paused",
			out:     "printer-is-accepting-jobs=true printer-state=3 printer-state-reasons=paused",
			wantErr: true,
		},
		{
			name:    "shutdown",
			out:     "printer-is-accepting-jobs=true printer-state=3 printer-state-reasons=shutdown",
			wantErr: true,
		},
		{
			name:    "stopped state 5",
			out:     "printer-is-accepting-jobs=true printer-state=5 printer-state-reasons=none",
			wantErr: true,
		},
		{
			name:    "not accepting jobs",
			out:     "printer-is-accepting-jobs=false printer-state=3 printer-state-reasons=none",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := parseCUPSPrinterStatus(tc.out)
			if (err != nil) != tc.wantErr {
				t.Errorf("parseCUPSPrinterStatus() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
