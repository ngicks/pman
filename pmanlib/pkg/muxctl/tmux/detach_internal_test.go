package tmux

import (
	"slices"
	"testing"
)

func TestRawKeyHex(t *testing.T) {
	for _, tc := range []struct {
		keys []string
		want []string
		ok   bool
	}{
		{[]string{"C-p", "C-q"}, []string{"10", "11"}, true},
		{[]string{"C-P", "C-@", "C-]", "x"}, []string{"10", "00", "1d", "78"}, true},
		{[]string{"C-p", "Enter"}, nil, false},
		{[]string{"C-1"}, nil, false},
		{[]string{"C-"}, nil, false},
		{[]string{"M-p"}, nil, false},
	} {
		got, ok := rawKeyHex(tc.keys)
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("rawKeyHex(%q) = %q, %v, want %q, %v", tc.keys, got, ok, tc.want, tc.ok)
		}
	}
}
