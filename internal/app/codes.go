package app

import (
	"crypto/rand"
	"fmt"
	"html/template"
	"math/big"
	"net/url"
	"strings"
)

// The Damm table finds every single wrong digit and every swap of two neighbours.
var damm = [10][10]byte{{0, 3, 1, 7, 5, 9, 8, 6, 4, 2}, {7, 0, 9, 2, 1, 5, 4, 8, 6, 3}, {4, 2, 0, 6, 8, 7, 1, 3, 5, 9}, {1, 7, 5, 0, 9, 8, 3, 4, 2, 6}, {6, 1, 2, 3, 0, 4, 5, 9, 7, 8}, {3, 6, 7, 4, 2, 0, 9, 5, 8, 1}, {5, 8, 6, 9, 7, 2, 0, 1, 3, 4}, {8, 9, 4, 5, 3, 6, 2, 0, 1, 7}, {9, 4, 3, 8, 6, 1, 7, 2, 0, 5}, {2, 5, 8, 1, 4, 3, 6, 7, 9, 0}}

func checkDigit(digits string) byte {
	k := byte(0)
	for i := range len(digits) {
		k = damm[k][digits[i]-'0']
	}
	return '0' + k
}

const parcelPrefix, bagPrefix = "DK", "BG"

// newCode makes a random code, so that nobody can count parcels or guess the next one.
func newCode(prefix string) string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000_000))
	d := fmt.Sprintf("%09d", n)
	return prefix + d + string(checkDigit(d))
}

func newPin() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(10000))
	return fmt.Sprintf("%04d", n)
}

// readCode cleans what a scanner or a person typed: spaces, dashes, small letters, Bangla digits, or the link of a QR code.
func readCode(v, prefix string) (string, error) {
	v = strings.TrimSpace(bangla.Replace(v))
	if strings.Contains(v, "://") {
		if u, err := url.Parse(v); err == nil {
			v = u.Path[strings.LastIndex(u.Path, "/")+1:]
		}
	}
	v = strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(v))
	d := strings.TrimPrefix(v, prefix)
	if len(d) != 10 || strings.Trim(d, "0123456789") != "" {
		return "", oops("A tracking code looks like " + prefix + " 12345 67890.")
	}
	if checkDigit(d[:9]) != d[9] {
		return "", oops("The check digit does not match. Read the code once more, one digit is wrong.")
	}
	return prefix + d, nil
}

// spaced writes a code in groups that are easy to read aloud.
func spaced(code string) string {
	if len(code) != 12 {
		return code
	}
	return code[:2] + " " + code[2:7] + " " + code[7:]
}

var code128 = strings.Fields("212222 222122 222221 121223 121322 131222 122213 122312 132212 221213 221312 231212 112232 122132 122231 113222 123122 123221 223211 221132 221231 213212 223112 312131 311222 321122 321221 312212 322112 322211 212123 212321 232121 111323 131123 131321 112313 132113 132311 211313 231113 231311 112133 112331 132131 113123 113321 133121 313121 211331 231131 213113 213311 213131 311123 311321 331121 312113 312311 332111 314111 221411 431111 111224 111422 121124 121421 141122 141221 112214 112412 122114 122411 142112 142211 241211 221114 413111 241112 134111 111242 121142 121241 114212 124112 124211 411212 421112 421211 212141 214121 412121 111143 111341 131141 114113 114311 411113 411311 113141 114131 311141 411131 211412 211214 211232 2331112")

// barValues encodes text in Code 128: letters in set B, an even run of digits at the end in the denser set C.
func barValues(text string) []int {
	cut := len(text)
	for cut > 0 && text[cut-1] >= '0' && text[cut-1] <= '9' {
		cut--
	}
	cut += (len(text) - cut) % 2
	v := []int{104}
	if cut == 0 {
		v[0] = 105
	}
	for i := range cut {
		v = append(v, int(text[i])-32)
	}
	if cut > 0 && cut < len(text) {
		v = append(v, 99)
	}
	for i := cut; i+1 < len(text); i += 2 {
		v = append(v, int(text[i]-'0')*10+int(text[i+1]-'0'))
	}
	sum := v[0]
	for i, x := range v[1:] {
		sum += (i + 1) * x
	}
	return append(v, sum%103, 106)
}

// Barcode draws a Code 128 barcode as SVG with the quiet zone scanners need.
func Barcode(text string) template.HTML {
	for _, r := range text {
		if r < 32 || r > 126 {
			return ""
		}
	}
	var path strings.Builder
	x := 10
	for _, v := range barValues(text) {
		for i, w := range code128[v] {
			n := int(w - '0')
			if i%2 == 0 {
				fmt.Fprintf(&path, "M%d 0h%dv40h-%dz", x, n, n)
			}
			x += n
		}
	}
	return template.HTML(fmt.Sprintf(`<svg class="barcode" viewBox="0 0 %d 40" preserveAspectRatio="none" shape-rendering="crispEdges" role="img" aria-label="Barcode %s"><path d="%s"/></svg>`, x+10, template.HTMLEscapeString(text), path.String()))
}
