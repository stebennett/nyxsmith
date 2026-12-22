package calc

import "testing"

func TestInRange(t *testing.T) {
	tests := []struct {
		n    int
		want bool
	}{{0, false}, {1, true}, {5, true}, {11, false}}
	for _, tt := range tests {
		if got := InRange(tt.n, 1, 10); got != tt.want {
			t.Errorf("InRange(%d, 1, 10) = %v, want %v", tt.n, got, tt.want)
		}
	}
}
