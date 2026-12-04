package sshx

import "testing"

func TestParseTarget(t *testing.T) {
	tests := []struct {
		in       string
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{"192.168.122.10", "192.168.122.10", 22, false},
		{"192.168.122.10:2222", "192.168.122.10", 2222, false},
		{"[::1]:2200", "::1", 2200, false},
		{"::1", "::1", 22, false},
		{"vm.local", "vm.local", 22, false},
		{"", "", 0, true},
		{"10.0.0.1:abc", "", 0, true},
		{"10.0.0.1:70000", "", 0, true},
		{"user@10.0.0.1", "", 0, true},
	}
	for _, tt := range tests {
		h, p, err := ParseTarget(tt.in, 22)
		if (err != nil) != tt.wantErr {
			t.Errorf("%q: err = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && (h != tt.wantHost || p != tt.wantPort) {
			t.Errorf("%q: got %s:%d, want %s:%d", tt.in, h, p, tt.wantHost, tt.wantPort)
		}
	}
}
