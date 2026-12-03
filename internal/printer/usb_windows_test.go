//go:build windows

package printer

import "testing"

func TestEvalWindowsPrinterStatus(t *testing.T) {
	tests := []struct {
		name       string
		attributes uint32
		status     uint32
		wantErr    bool
	}{
		{name: "ready", attributes: 0, status: 0, wantErr: false},
		{name: "work offline attribute", attributes: 0x00000400, status: 0, wantErr: true},
		{name: "status offline", attributes: 0, status: 0x00000080, wantErr: true},
		{name: "status not available", attributes: 0, status: 0x00001000, wantErr: true},
		{name: "status paused", attributes: 0, status: 0x00000001, wantErr: true},
		{name: "status error", attributes: 0, status: 0x00000002, wantErr: true},
		{name: "status server unknown", attributes: 0, status: 0x00800000, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := evalWindowsPrinterStatus(tc.attributes, tc.status)
			if (err != nil) != tc.wantErr {
				t.Errorf("evalWindowsPrinterStatus(%#x, %#x) error = %v, wantErr %v", tc.attributes, tc.status, err, tc.wantErr)
			}
		})
	}
}
