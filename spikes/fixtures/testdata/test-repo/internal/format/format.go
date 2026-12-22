// Package format holds a small number formatter.
package format

import "strconv"

// Signed formats n with a leading sign. Zero has no sign.
func Signed(n int) string {
	if n > 0 {
		return "+" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
