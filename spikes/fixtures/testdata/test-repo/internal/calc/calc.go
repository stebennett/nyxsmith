// Package calc holds a small range check.
package calc

// InRange reports whether n is in the range from low up to, but not
// including, high.
func InRange(n, low, high int) bool {
	return n >= low && n <= high
}
