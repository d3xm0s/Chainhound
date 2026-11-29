package quantity

import (
	"math/big"
	"strings"
	"testing"
)

func TestUint256Boundary(t *testing.T) {
	max, ok := Uint256(strings.Repeat("f", 64), 16)
	if !ok || max.BitLen() != 256 {
		t.Fatal("largest chain word rejected")
	}
	if n, ok := Uint256(max.String(), 10); !ok || n.Cmp(max) != 0 {
		t.Fatal("decimal boundary rejected")
	}
	if _, ok := Uint256(max.Add(max, big.NewInt(1)).String(), 10); ok {
		t.Fatal("overflow accepted")
	}
	for _, s := range []string{"", "+1", "-1", "01.0", "NaN", strings.Repeat("0", 79)} {
		if _, ok := Uint256(s, 10); ok {
			t.Errorf("accepted invalid digits %q", s)
		}
	}
}
