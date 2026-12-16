package tmux

import (
	"slices"
	"testing"
)

func TestParseManagedSessionIDs(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		fail bool
	}{
		{in: ""},
		{in: "am_first\r\nother\r\nam_second\r\n", want: []string{"first", "second"}},
		{in: "\n", fail: true},
		{in: "am_first\r\n\r\n", fail: true},
		{in: " \nother\n", fail: true},
		{in: "am_\n", fail: true},
	} {
		got, err := parseManagedSessionIDs(tc.in)
		if (err != nil) != tc.fail || !slices.Equal(got, tc.want) {
			t.Errorf("inventory %q = %v, %v, want %v with failure=%t", tc.in, got, err, tc.want, tc.fail)
		}
	}
}
