package app

import (
	"bytes"
	"strings"
	"testing"
)

func TestCheckDigit(t *testing.T) {
	if got := checkDigit("572"); got != '4' {
		t.Fatalf("published Damm example: got %c", got)
	}
	for range 50 {
		c := newCode(parcelPrefix)
		if got, err := readCode(strings.ToLower(spaced(c)), parcelPrefix); err != nil || got != c {
			t.Fatalf("%s read as %q, %v", c, got, err)
		}
		for i := 2; i < len(c); i++ {
			for d := byte('0'); d <= '9'; d++ {
				if x := c[:i] + string(d) + c[i+1:]; x != c {
					if _, err := readCode(x, parcelPrefix); err == nil {
						t.Fatalf("wrong digit accepted: %s for %s", x, c)
					}
				}
			}
			if i+1 < len(c) && c[i] != c[i+1] {
				if _, err := readCode(c[:i]+c[i+1:i+2]+c[i:i+1]+c[i+2:], parcelPrefix); err == nil {
					t.Fatalf("swapped digits accepted in %s at %d", c, i)
				}
			}
		}
	}
	c := newCode(parcelPrefix)
	for _, v := range []string{"https://x.test/t/" + c, " " + c[2:] + " ", strings.NewReplacer("0", "০", "1", "১", "2", "২", "3", "৩", "4", "৪", "5", "৫", "6", "৬", "7", "৭", "8", "৮", "9", "৯").Replace(c)} {
		if got, err := readCode(v, parcelPrefix); err != nil || got != c {
			t.Errorf("%q read as %q, %v", v, got, err)
		}
	}
	if _, err := readCode("BG"+c[2:], parcelPrefix); err == nil {
		t.Error("a bag code was taken for a parcel")
	}
}

// unbar reads a barcode back from its bar widths.
func unbar(t *testing.T, values []int) string {
	t.Helper()
	widths := ""
	for _, v := range values {
		widths += code128[v]
	}
	index := map[string]int{}
	for i, p := range code128 {
		index[p] = i
	}
	got := []int{}
	for len(widths) > 7 {
		v, ok := index[widths[:6]]
		if !ok {
			t.Fatalf("unknown pattern %s", widths[:6])
		}
		got, widths = append(got, v), widths[6:]
	}
	if widths != "2331112" {
		t.Fatalf("stop pattern is %s", widths)
	}
	sum := got[0]
	for i, v := range got[1 : len(got)-1] {
		sum += (i + 1) * v
	}
	if sum%103 != got[len(got)-1] {
		t.Fatal("wrong checksum")
	}
	c, out := got[0] == 105, ""
	for _, v := range got[1 : len(got)-1] {
		switch {
		case c:
			out += string(rune('0'+v/10)) + string(rune('0'+v%10))
		case v == 99:
			c = true
		default:
			out += string(rune(v + 32))
		}
	}
	return out
}

func TestBarcode(t *testing.T) {
	seen := map[string]bool{}
	for i, p := range code128 {
		sum := 0
		for _, w := range p {
			sum += int(w - '0')
		}
		if want := map[bool]int{true: 13, false: 11}[i == 106]; sum != want || seen[p] {
			t.Errorf("pattern %d is damaged: %s", i, p)
		}
		seen[p] = true
	}
	for _, v := range []string{"DK4829130671", "BG0000000000", "123456", "A1", "ABC"} {
		if got := unbar(t, barValues(v)); got != v {
			t.Errorf("%s reads as %s", v, got)
		}
	}
	if !strings.Contains(string(Barcode("DK4829130671")), "<path") || Barcode("ঢাকা") != "" {
		t.Error("barcode drawing")
	}
}

// unqr reads a QR code the way a scanner does: format, mask, blocks, error check, text.
func unqr(t *testing.T, g *grid) string {
	t.Helper()
	ver := (g.n - 17) / 4
	f := 0
	for i := range 15 {
		x, y := g.n-1-i, 8
		if i >= 8 {
			x, y = 8, g.n-15+i
		}
		if g.dark[y][x] {
			f |= 1 << i
		}
	}
	f ^= 0x5412
	if bch(f>>10, 0x537, 10) != f || f>>13 != 0 {
		t.Fatalf("format information is damaged: %015b", f)
	}
	mask, spec := f>>10&7, qrSpecs[ver]
	raw, i := []byte{}, 0
	g.walk(func(x, y int) {
		if i%8 == 0 {
			raw = append(raw, 0)
		}
		if g.dark[y][x] != qrMask(mask, x, y) {
			raw[i/8] |= 0x80 >> (i % 8)
		}
		i++
	})
	n := spec.blocks1 + spec.blocks2
	blocks := make([][]byte, n)
	pos := 0
	for c := range max(spec.data1, spec.data2) {
		for b := range n {
			if b < spec.blocks1 && c >= spec.data1 {
				continue
			}
			blocks[b], pos = append(blocks[b], raw[pos]), pos+1
		}
	}
	data := []byte{}
	for _, b := range blocks {
		data = append(data, b...)
	}
	for range spec.ecc {
		for b := range n {
			blocks[b], pos = append(blocks[b], raw[pos]), pos+1
		}
	}
	for bi, b := range blocks {
		for r := range spec.ecc { // every syndrome of an intact block is zero
			v := byte(0)
			for _, x := range b {
				v = gfMul(v, gfExp[r]) ^ x
			}
			if v != 0 {
				t.Fatalf("block %d fails its error check", bi)
			}
		}
	}
	bit := 0
	take := func(k int) (v int) {
		for range k {
			v = v<<1 | int(data[bit/8]>>(7-bit%8)&1)
			bit++
		}
		return
	}
	if take(4) != 4 {
		t.Fatal("not byte mode")
	}
	size := 8
	if ver > 9 {
		size = 16
	}
	out := make([]byte, take(size))
	for i := range out {
		out[i] = byte(take(8))
	}
	return string(out)
}

func TestQR(t *testing.T) {
	// the worked example of the standard: 32 91 11 78 … gives these ten correction bytes
	msg := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	if got := reedSolomon(msg, 10); !bytes.Equal(got, []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}) {
		t.Errorf("Reed-Solomon: %v", got)
	}
	if bch(5, 0x537, 10)^0x5412 != 0b100000011001110 { // level M, mask 5
		t.Errorf("format bits: %015b", bch(5, 0x537, 10)^0x5412)
	}
	if bch(7, 0x1f25, 12) != 0b000111110010010100 {
		t.Error("version bits")
	}
	for n := 1; n <= 213; n += 4 {
		v := strings.Repeat("https://courier.test/t/DK4829130671?", 7)[:n]
		g, err := qrEncode(v)
		if err != nil {
			t.Fatal(n, err)
		}
		if got := unqr(t, g); got != v {
			t.Fatalf("%d bytes read as %q", n, got)
		}
	}
	if _, err := qrEncode(strings.Repeat("x", 214)); err == nil {
		t.Error("too long a text was accepted")
	}
}
