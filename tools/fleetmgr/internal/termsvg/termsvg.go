// Package termsvg turns one frame of a terminal program's screen into an SVG
// picture for the documentation. The same frame and palette always give the
// same bytes, so a check can compare committed pictures with fresh ones.
package termsvg

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Palette is the colours a picture is drawn in: what a terminal would show for
// its default colours and its sixteen named ones.
type Palette struct {
	Name       string     // "dark" or "light"
	Background string     // "#rrggbb"
	Foreground string     // "#rrggbb"
	ANSI       [16]string // 0-7 normal, 8-15 bright
}

// Dark and Light are the two palettes the pictures come in (after GitHub's
// Primer colours).
var (
	Dark = Palette{
		Name: "dark", Background: "#0d1117", Foreground: "#e6edf3",
		ANSI: [16]string{
			"#484f58", "#ff7b72", "#3fb950", "#d29922", "#58a6ff", "#bc8cff", "#39c5cf", "#b1bac4",
			"#8b949e", "#ffa198", "#56d364", "#e3b341", "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc",
		},
	}
	Light = Palette{
		Name: "light", Background: "#ffffff", Foreground: "#1f2328",
		ANSI: [16]string{
			"#24292f", "#cf222e", "#116329", "#4d2d00", "#0969da", "#8250df", "#1b7c83", "#6e7781",
			"#59636e", "#a40e26", "#1a7f37", "#633c01", "#218bff", "#a475f9", "#3192aa", "#8c959f",
		},
	}
)

// Pair is one colour of text on one background, as a frame uses it.
type Pair struct {
	FG, BG string  // "#rrggbb"
	Ratio  float64 // WCAG 2 contrast ratio
	Sample string  // some of the text drawn in it, for messages
}

// The picture's geometry, in px.
const (
	fontSize = 15
	cellW    = 9
	cellH    = 20
	baseline = 15
	padding  = 16
	radius   = 4.5
)

// cell is one column of a row. The second column of a wide character is a
// cont cell that repeats the first one's look and draws nothing.
type cell struct {
	text     string
	fg, bg   string
	bold     bool
	italic   bool
	under    bool
	cont     bool
	box      rune // the box-drawing character, when it is drawn as lines
	visible  bool // a character that shows (not a space)
	hasBlank bool // the background is not the default one
}

// pen is the text style in force while a frame is read.
type pen struct {
	fg, bg              string // "" is the default
	bold, faint, italic bool
	under, reverse      bool
}

// parse reads frame into rows of cells.
func parse(frame string, p Palette) [][]cell {
	frame = strings.TrimSuffix(frame, "\n")
	rows := [][]cell{nil}
	var st pen
	var state byte
	parser := ansi.NewParser()
	row := 0
	for rest := frame; len(rest) > 0; {
		seq, width, n, ns := ansi.DecodeSequence(rest, state, parser)
		state = ns
		rest = rest[n:]
		switch {
		case seq == "\n":
			rows = append(rows, nil)
			row++
		case seq == "\t":
			for ok := true; ok; ok = len(rows[row])%8 != 0 {
				rows[row] = append(rows[row], st.cell(" ", p))
			}
		case seq == "" || seq[0] < 0x20 || seq[0] == 0x7f:
			if isSGR(seq, parser) {
				st.apply(parser.Params(), p)
			}
		case width == 0:
			if l := len(rows[row]); l > 0 {
				rows[row][l-1].text += seq
			}
		default:
			c := st.cell(seq, p)
			if _, ok := boxEdges[[]rune(seq)[0]]; ok && len([]rune(seq)) == 1 {
				c.box = []rune(seq)[0]
			}
			rows[row] = append(rows[row], c)
			if width > 1 {
				c.cont = true
				rows[row] = append(rows[row], c)
			}
		}
	}
	return rows
}

// isSGR says whether seq is a "set graphic rendition" sequence, ESC [ ... m.
func isSGR(seq string, parser *ansi.Parser) bool {
	if !strings.HasPrefix(seq, "\x1b[") {
		return false
	}
	c := ansi.Cmd(parser.Command())
	return c.Final() == 'm' && c.Prefix() == 0 && c.Intermediate() == 0
}

// cell makes a cell holding text, drawn in the pen's look.
func (self pen) cell(text string, p Palette) cell {
	fg, bg := lower(p.Foreground), lower(p.Background)
	if self.fg != "" {
		fg = self.fg
	}
	if self.bg != "" {
		bg = self.bg
	}
	if self.reverse {
		fg, bg = bg, fg
	}
	if self.faint {
		fg = mix(fg, bg)
	}
	return cell{text: text, fg: fg, bg: bg, bold: self.bold, italic: self.italic, under: self.under,
		visible: strings.TrimSpace(text) != "", hasBlank: bg != lower(p.Background)}
}

// apply changes the pen as the SGR parameters say.
func (self *pen) apply(params ansi.Params, p Palette) {
	if len(params) == 0 {
		*self = pen{}
		return
	}
	for i := 0; i < len(params); i++ {
		code, _, _ := params.Param(i, 0)
		// The sub-parameters (after colons) of this one.
		var sub []int
		for j := i; j < len(params) && params[j].HasMore(); j++ {
			v, _, _ := params.Param(j+1, 0)
			sub = append(sub, v)
		}
		i += len(sub)
		switch {
		case code == 0:
			*self = pen{}
		case code == 1:
			self.bold = true
		case code == 2:
			self.faint = true
		case code == 3:
			self.italic = true
		case code == 4:
			self.under = len(sub) == 0 || sub[0] != 0
		case code == 7:
			self.reverse = true
		case code == 22:
			self.bold, self.faint = false, false
		case code == 23:
			self.italic = false
		case code == 24:
			self.under = false
		case code == 27:
			self.reverse = false
		case code >= 30 && code <= 37:
			self.fg = lower(p.ANSI[code-30])
		case code >= 90 && code <= 97:
			self.fg = lower(p.ANSI[code-90+8])
		case code >= 40 && code <= 47:
			self.bg = lower(p.ANSI[code-40])
		case code >= 100 && code <= 107:
			self.bg = lower(p.ANSI[code-100+8])
		case code == 39:
			self.fg = ""
		case code == 49:
			self.bg = ""
		case code == 38 || code == 48:
			args := sub
			if len(args) == 0 { // the semicolon form takes the next parameters
				args = readArgs(params, i+1)
				i += len(args)
			}
			if c, ok := colour(args, p); ok {
				if code == 38 {
					self.fg = c
				} else {
					self.bg = c
				}
			}
		}
	}
}

// readArgs reads the parameters after a 38 or 48: 5;n or 2;r;g;b.
func readArgs(params ansi.Params, from int) []int {
	get := func(k int) int { v, _, _ := params.Param(from+k, 0); return v }
	if from >= len(params) {
		return nil
	}
	switch get(0) {
	case 5:
		return []int{5, get(1)}
	case 2:
		return []int{2, get(1), get(2), get(3)}
	}
	return nil
}

// colour turns the arguments of a 38 or 48 into a colour.
func colour(args []int, p Palette) (string, bool) {
	switch {
	case len(args) >= 2 && args[0] == 5:
		return xterm(args[1], p)
	case len(args) >= 4 && args[0] == 2:
		n := len(args)
		return rgb(args[n-3], args[n-2], args[n-1]), true
	}
	return "", false
}

// xterm is colour n of the 256-colour table.
func xterm(n int, p Palette) (string, bool) {
	switch {
	case n < 0 || n > 255:
		return "", false
	case n < 16:
		return lower(p.ANSI[n]), true
	case n < 232:
		levels := [6]int{0, 95, 135, 175, 215, 255}
		n -= 16
		return rgb(levels[n/36], levels[n/6%6], levels[n%6]), true
	}
	g := 8 + 10*(n-232)
	return rgb(g, g, g), true
}

func rgb(r, g, b int) string {
	clamp := func(v int) int { return max(0, min(255, v)) }
	return fmt.Sprintf("#%02x%02x%02x", clamp(r), clamp(g), clamp(b))
}

func lower(c string) string { return strings.ToLower(c) }

// channels reads "#rrggbb".
func channels(c string) (r, g, b int) {
	v, _ := strconv.ParseUint(strings.TrimPrefix(c, "#"), 16, 32)
	return int(v >> 16 & 255), int(v >> 8 & 255), int(v & 255)
}

// mix is fg faded 40% towards bg, which is how faint text looks.
func mix(fg, bg string) string {
	fr, fgc, fb := channels(fg)
	br, bgc, bb := channels(bg)
	m := func(f, b int) int { return (f*60 + b*40 + 50) / 100 }
	return rgb(m(fr, br), m(fgc, bgc), m(fb, bb))
}

// Ratio is the WCAG 2 contrast ratio of two "#rrggbb" colours.
func Ratio(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(c string) float64 {
	r, g, b := channels(c)
	lin := func(v int) float64 {
		s := float64(v) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// Pairs is every distinct pair of colours a visible character of frame is drawn
// in (not spaces, not the box-drawing characters drawn as lines), with its
// contrast ratio, sorted by FG then BG.
func Pairs(frame string, p Palette) []Pair {
	type key struct{ fg, bg string }
	seen := map[key]*Pair{}
	for _, row := range parse(frame, p) {
		for _, c := range row {
			if c.cont || c.box != 0 || !c.visible {
				continue
			}
			k := key{c.fg, c.bg}
			pr := seen[k]
			if pr == nil {
				pr = &Pair{FG: c.fg, BG: c.bg, Ratio: Ratio(c.fg, c.bg)}
				seen[k] = pr
			}
			if len([]rune(pr.Sample)) < 24 {
				pr.Sample += c.text
			}
		}
	}
	out := make([]Pair, 0, len(seen))
	for _, pr := range seen {
		out = append(out, *pr)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FG != out[j].FG {
			return out[i].FG < out[j].FG
		}
		return out[i].BG < out[j].BG
	})
	return out
}

// Box-drawing characters and the edges of the cell each touches.
const (
	left = 1 << iota
	right
	up
	down
)

var boxEdges = map[rune]int{
	'─': left | right, '│': up | down,
	'┌': right | down, '┐': left | down, '└': right | up, '┘': left | up,
	'╭': right | down, '╮': left | down, '╰': right | up, '╯': left | up,
	'├': up | down | right, '┤': up | down | left,
	'┬': left | right | down, '┴': left | right | up, '┼': left | right | up | down,
}

// num writes v as short as it can: 4.5 stays 4.5 and 18 stays 18.
func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// seg is a straight line, horizontal or vertical, with its start before its end.
type seg struct{ x0, y0, x1, y1 float64 }

// boxParts is what draws box character r in the cell at (x, y): straight lines
// to be merged with their neighbours, and path data for the arcs and the sharp
// corners, which stay as they are.
func boxParts(r rune, x, y float64) (segs []seg, other string) {
	e := boxEdges[r]
	cx, cy := x+cellW/2.0, y+cellH/2.0
	pt := func(px, py float64) string { return num(px) + " " + num(py) }
	// The rounded corners: a quarter circle from the horizontal edge to the
	// vertical one, then a straight line on to the cell's edge.
	if strings.ContainsRune("╭╮╰╯", r) {
		hx := x
		if e&right != 0 {
			hx = x + cellW
		}
		ay, sweep := cy+radius, 0
		edge := y + cellH
		if e&up != 0 {
			ay, edge = cy-radius, y
		}
		if (e&right != 0) == (e&up != 0) {
			sweep = 1
		}
		other = fmt.Sprintf("M%s A%s %s 0 0 %d %s", pt(hx, cy), num(radius), num(radius), sweep, pt(cx, ay))
		return []seg{{cx, min(ay, edge), cx, max(ay, edge)}}, other
	}
	x0, x1, y0, y1 := x, x+cellW, y, y+cellH
	h, v := e&(left|right), e&(up|down)
	if h != 0 && v != 0 && h != left|right && v != up|down {
		// A sharp corner is one joined stroke.
		hx, vy := x0, y0
		if h == right {
			hx = x1
		}
		if v == down {
			vy = y1
		}
		return nil, "M" + pt(hx, cy) + " L" + pt(cx, cy) + " L" + pt(cx, vy)
	}
	switch h {
	case left | right:
		segs = append(segs, seg{x0, cy, x1, cy})
	case left:
		segs = append(segs, seg{x0, cy, cx, cy})
	case right:
		segs = append(segs, seg{cx, cy, x1, cy})
	}
	switch v {
	case up | down:
		segs = append(segs, seg{cx, y0, cx, y1})
	case up:
		segs = append(segs, seg{cx, y0, cx, cy})
	case down:
		segs = append(segs, seg{cx, cy, cx, y1})
	}
	return segs, ""
}

// joinSegs merges lines that continue each other (or overlap) into one, and
// writes them as path data: the horizontal ones by y then x, then the vertical
// ones by x then y.
func joinSegs(segs []seg) []string {
	var hs, vs []seg
	for _, s := range segs {
		if s.y0 == s.y1 {
			hs = append(hs, s)
		} else {
			vs = append(vs, s)
		}
	}
	sort.Slice(hs, func(i, j int) bool {
		if hs[i].y0 != hs[j].y0 {
			return hs[i].y0 < hs[j].y0
		}
		return hs[i].x0 < hs[j].x0
	})
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].x0 != vs[j].x0 {
			return vs[i].x0 < vs[j].x0
		}
		return vs[i].y0 < vs[j].y0
	})
	var out []string
	pt := func(px, py float64) string { return num(px) + " " + num(py) }
	for i := 0; i < len(hs); {
		s := hs[i]
		for i++; i < len(hs) && hs[i].y0 == s.y0 && hs[i].x0 <= s.x1; i++ {
			s.x1 = max(s.x1, hs[i].x1)
		}
		out = append(out, "M"+pt(s.x0, s.y0)+" L"+pt(s.x1, s.y1))
	}
	for i := 0; i < len(vs); {
		s := vs[i]
		for i++; i < len(vs) && vs[i].x0 == s.x0 && vs[i].y0 <= s.y1; i++ {
			s.y1 = max(s.y1, vs[i].y1)
		}
		out = append(out, "M"+pt(s.x0, s.y0)+" L"+pt(s.x1, s.y1))
	}
	return out
}

// Render draws frame as an SVG document; title goes in its <title>.
func Render(frame, title string, p Palette) string {
	rows := parse(frame, p)
	cols := 0
	for ri, row := range rows {
		n := len(row)
		for n > 0 && row[n-1].text == " " && !row[n-1].hasBlank {
			n--
		}
		rows[ri] = row[:n]
		cols = max(cols, n)
	}
	w, h := float64(cols*cellW+2*padding), float64(len(rows)*cellH+2*padding)
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	line(`<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s" role="img" aria-labelledby="title" font-family="ui-monospace, SFMono-Regular, Menlo, Consolas, 'DejaVu Sans Mono', 'Liberation Mono', monospace" font-size="%d" xml:space="preserve">`,
		num(w), num(h), num(w), num(h), fontSize)
	line(`<title id="title">%s</title>`, escaper.Replace(title))
	line(`<style>text{white-space:pre}</style>`)
	line(`<rect width="100%%" height="100%%" rx="8" fill="%s"/>`, lower(p.Background))

	rowY := func(r int) float64 { return float64(padding + r*cellH) }
	colX := func(c int) float64 { return float64(padding + c*cellW) }

	// Backgrounds.
	for r, row := range rows {
		for c := 0; c < len(row); {
			if !row[c].hasBlank {
				c++
				continue
			}
			e := c
			for e < len(row) && row[e].hasBlank && row[e].bg == row[c].bg {
				e++
			}
			line(`<rect x="%s" y="%s" width="%s" height="%d" fill="%s"/>`,
				num(colX(c)), num(rowY(r)), num(float64((e-c)*cellW)), cellH, row[c].bg)
			c = e
		}
	}

	// Box drawing, one path per colour.
	segs, others := map[string][]seg{}, map[string][]string{}
	for r, row := range rows {
		for c, ce := range row {
			if ce.box != 0 && !ce.cont {
				ss, o := boxParts(ce.box, colX(c), rowY(r))
				segs[ce.fg] = append(segs[ce.fg], ss...)
				if o != "" {
					others[ce.fg] = append(others[ce.fg], o)
				}
			}
		}
	}
	colours := make([]string, 0, len(segs))
	for k := range segs {
		colours = append(colours, k)
	}
	sort.Strings(colours)
	for _, k := range colours {
		d := append(joinSegs(segs[k]), others[k]...)
		line(`<path d="%s" stroke="%s" stroke-width="1.2" fill="none"/>`, strings.Join(d, " "), k)
	}
	// Text, in runs of one look.
	same := func(a, b cell) bool {
		return a.fg == b.fg && a.bold == b.bold && a.italic == b.italic && a.under == b.under
	}
	for r, row := range rows {
		for c := 0; c < len(row); {
			if row[c].box != 0 {
				c++
				continue
			}
			e := c
			for e < len(row) && row[e].box == 0 && same(row[e], row[c]) {
				e++
			}
			s, t := c, e
			for s < t && row[s].text == " " {
				s++
			}
			for t > s && row[t-1].text == " " {
				t--
			}
			if s < t {
				var text strings.Builder
				for _, ce := range row[s:t] {
					if !ce.cont {
						text.WriteString(ce.text)
					}
				}
				attrs := ""
				if row[c].bold {
					attrs += ` font-weight="bold"`
				}
				if row[c].italic {
					attrs += ` font-style="italic"`
				}
				if row[c].under {
					attrs += ` text-decoration="underline"`
				}
				line(`<text x="%s" y="%s" fill="%s" textLength="%d" lengthAdjust="spacingAndGlyphs"%s>%s</text>`,
					num(colX(s)), num(rowY(r)+baseline), row[c].fg, (t-s)*cellW, attrs, escaper.Replace(text.String()))
			}
			c = e
		}
	}
	b.WriteString("</svg>\n")
	return b.String()
}
