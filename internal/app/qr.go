package app

import (
	"errors"
	"fmt"
	"html/template"
	"strings"
)

// A small QR encoder: byte mode, error correction level M, versions 1 to 10 (up to 213 bytes).

type qrSpec struct{ ecc, blocks1, data1, blocks2, data2 int }

var qrSpecs = [...]qrSpec{{}, {10, 1, 16, 0, 0}, {16, 1, 28, 0, 0}, {26, 1, 44, 0, 0}, {18, 2, 32, 0, 0}, {24, 2, 43, 0, 0}, {16, 4, 27, 0, 0}, {18, 4, 31, 0, 0}, {22, 2, 38, 2, 39}, {22, 3, 36, 2, 37}, {26, 4, 43, 1, 44}}

var qrAlign = [...][]int{nil, nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50}}

func (q qrSpec) data() int { return q.blocks1*q.data1 + q.blocks2*q.data2 }

var gfExp, gfLog = func() (e [512]byte, l [256]int) {
	x := 1
	for i := range 255 {
		e[i], l[x] = byte(x), i
		if x <<= 1; x > 255 {
			x ^= 0x11d
		}
	}
	copy(e[255:], e[:255])
	return
}()

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[gfLog[a]+gfLog[b]]
}

// reedSolomon returns the n correction bytes of a block.
func reedSolomon(data []byte, n int) []byte {
	gen := []byte{1}
	for i := range n {
		next := make([]byte, len(gen)+1)
		for j, g := range gen {
			next[j] ^= g
			next[j+1] ^= gfMul(g, gfExp[i])
		}
		gen = next
	}
	rem := make([]byte, n)
	for _, d := range data {
		f := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for i := range n {
			rem[i] ^= gfMul(gen[i+1], f)
		}
	}
	return rem
}

type grid struct {
	n         int
	dark, set [][]bool // set marks function patterns that carry no data
}

func (g *grid) put(x, y int, v bool) {
	if x >= 0 && y >= 0 && x < g.n && y < g.n {
		g.dark[y][x], g.set[y][x] = v, true
	}
}

func bch(v, gen, bits int) int {
	r := v << bits
	for i := 17; i >= bits; i-- {
		if r>>i&1 == 1 {
			r ^= gen << (i - bits)
		}
	}
	return v<<bits | r
}

func (g *grid) format(mask int) {
	f := bch(0<<3|mask, 0x537, 10) ^ 0x5412 // level M is 00
	n := g.n
	for i := range 15 {
		v := f>>i&1 == 1
		switch {
		case i < 6:
			g.put(8, i, v)
		case i < 8:
			g.put(8, i+1, v)
		case i == 8:
			g.put(7, 8, v)
		default:
			g.put(14-i, 8, v)
		}
		if i < 8 {
			g.put(n-1-i, 8, v)
		} else {
			g.put(8, n-15+i, v)
		}
	}
	g.put(8, n-8, true)
}

func qrBase(ver int) *grid {
	n := 17 + 4*ver
	g := &grid{n: n, dark: make([][]bool, n), set: make([][]bool, n)}
	for i := range n {
		g.dark[i], g.set[i] = make([]bool, n), make([]bool, n)
	}
	for i := range n {
		g.put(6, i, i%2 == 0)
		g.put(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {n - 4, 3}, {3, n - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				d := max(dx, -dx, dy, -dy)
				g.put(c[0]+dx, c[1]+dy, d != 2 && d != 4)
			}
		}
	}
	al := qrAlign[ver]
	for i, x := range al {
		for j, y := range al {
			if i == 0 && j == 0 || i == 0 && j == len(al)-1 || i == len(al)-1 && j == 0 {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					g.put(x+dx, y+dy, max(dx, -dx, dy, -dy) != 1)
				}
			}
		}
	}
	if ver >= 7 {
		v := bch(ver, 0x1f25, 12)
		for i := range 18 {
			b := v>>i&1 == 1
			g.put(n-11+i%3, i/3, b)
			g.put(i/3, n-11+i%3, b)
		}
	}
	g.format(0)
	return g
}

func qrMask(m, x, y int) bool {
	switch m {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	}
	return ((x+y)%2+x*y%3)%2 == 0
}

// walk visits the data modules in the order in which bits are placed.
func (g *grid) walk(fn func(x, y int)) {
	up := true
	for right := g.n - 1; right > 0; right -= 2 {
		if right == 6 {
			right--
		}
		for i := range g.n {
			y := i
			if up {
				y = g.n - 1 - i
			}
			for _, x := range [2]int{right, right - 1} {
				if !g.set[y][x] {
					fn(x, y)
				}
			}
		}
		up = !up
	}
}

func (g *grid) penalty() int {
	p, n, dark := 0, g.n, 0
	at := func(a, b int, flip bool) bool {
		if flip {
			return g.dark[a][b]
		}
		return g.dark[b][a]
	}
	for _, flip := range []bool{false, true} {
		for i := range n {
			run, bits := 0, 0
			for j := range n {
				if j > 0 && at(j, i, flip) == at(j-1, i, flip) {
					run++
				} else {
					run = 1
				}
				if run == 5 {
					p += 3
				} else if run > 5 {
					p++
				}
				bits = bits << 1 & 0x7ff
				if at(j, i, flip) {
					bits |= 1
				}
				if j >= 10 && (bits == 0x5d0 || bits == 0x05d) {
					p += 40
				}
			}
		}
	}
	for y := range n {
		for x := range n {
			if g.dark[y][x] {
				dark++
			}
			if x > 0 && y > 0 && g.dark[y][x] == g.dark[y-1][x] && g.dark[y][x] == g.dark[y][x-1] && g.dark[y][x] == g.dark[y-1][x-1] {
				p += 3
			}
		}
	}
	d := dark*20 - n*n*10
	return p + max(d, -d)/(n*n)*10
}

// qrEncode returns the modules of a QR code.
func qrEncode(text string) (*grid, error) {
	ver := 1
	head := func() int {
		if ver > 9 {
			return 3
		}
		return 2
	}
	for ; ; ver++ {
		if ver >= len(qrSpecs) {
			return nil, errors.New("text is too long for a QR code")
		}
		if len(text)+head() <= qrSpecs[ver].data() {
			break
		}
	}
	spec := qrSpecs[ver]
	bits := []bool{}
	add := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, v>>i&1 == 1)
		}
	}
	add(4, 4)
	add(len(text), (head()-1)*8)
	for i := range len(text) {
		add(int(text[i]), 8)
	}
	total := spec.data()
	add(0, min(4, total*8-len(bits)))
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	for pad := 0xec; len(bits) < total*8; pad ^= 0xec ^ 0x11 {
		add(pad, 8)
	}
	data := make([]byte, total)
	for i, b := range bits {
		if b {
			data[i/8] |= 0x80 >> (i % 8)
		}
	}
	var blocks, ecc [][]byte
	for i := range spec.blocks1 + spec.blocks2 {
		n := spec.data1
		if i >= spec.blocks1 {
			n = spec.data2
		}
		blocks, ecc = append(blocks, data[:n]), append(ecc, reedSolomon(data[:n], spec.ecc))
		data = data[n:]
	}
	out := []byte{}
	for i := range max(spec.data1, spec.data2) {
		for _, b := range blocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := range spec.ecc {
		for _, b := range ecc {
			out = append(out, b[i])
		}
	}
	var best *grid
	low := 0
	for m := range 8 {
		g, i := qrBase(ver), 0
		g.walk(func(x, y int) {
			v := i/8 < len(out) && out[i/8]>>(7-i%8)&1 == 1
			g.dark[y][x] = v != qrMask(m, x, y)
			i++
		})
		g.format(m)
		if p := g.penalty(); best == nil || p < low {
			best, low = g, p
		}
	}
	return best, nil
}

// QR draws a QR code as SVG.
func QR(text string) template.HTML {
	g, err := qrEncode(text)
	if err != nil {
		return ""
	}
	var path strings.Builder
	for y := range g.n {
		for x := 0; x < g.n; x++ {
			if g.dark[y][x] {
				w := 1
				for x+w < g.n && g.dark[y][x+w] {
					w++
				}
				fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", x+4, y+4, w, w)
				x += w - 1
			}
		}
	}
	return template.HTML(fmt.Sprintf(`<svg class="qr" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="QR code"><path d="%s"/></svg>`, g.n+8, g.n+8, path.String()))
}
