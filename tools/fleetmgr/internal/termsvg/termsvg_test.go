package termsvg

import (
	"encoding/xml"
	"io"
	"math"
	"strings"
	"testing"
)

func has(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
}

func TestBasicColours(t *testing.T) {
	out := Render("\x1b[31mred\x1b[0m plain \x1b[1;94mbright\x1b[0m", "t", Dark)
	has(t, out, `fill="#ff7b72" textLength="27"`+` lengthAdjust="spacingAndGlyphs">red</text>`)
	has(t, out, `>plain</text>`)
	has(t, out, `fill="#79c0ff" textLength="54" lengthAdjust="spacingAndGlyphs" font-weight="bold">bright</text>`)
	has(t, out, `width="176" height="52"`)
}

func TestColours256AndTruecolour(t *testing.T) {
	cases := map[string]string{
		"\x1b[38;5;196mx":        `fill="#ff0000"`,
		"\x1b[38;5;240mx":        `fill="#585858"`,
		"\x1b[38;5;2mx":          `fill="#3fb950"`,
		"\x1b[38:5:21mx":         `fill="#0000ff"`,
		"\x1b[38;2;1;2;3mx":      `fill="#010203"`,
		"\x1b[38:2::10:20:30mx":  `fill="#0a141e"`,
		"\x1b[38:2:10:20:30mx":   `fill="#0a141e"`,
		"\x1b[48;2;255;0;0;32mx": `fill="#ff0000"/>`,
	}
	for in, want := range cases {
		has(t, Render(in, "t", Dark), want)
	}
	// 48;2;255;0;0 then 32 sets a green foreground.
	has(t, Render("\x1b[48;2;255;0;0;32mx", "t", Dark), `fill="#3fb950"`)
}

func TestResetReverseFaint(t *testing.T) {
	out := Render("\x1b[31ma\x1b[mb\x1b[31;0mc", "t", Light)
	if strings.Count(out, `fill="#1f2328"`) != 1 {
		t.Errorf("reset: %s", out)
	}
	rev := Render("\x1b[7mab", "t", Light)
	has(t, rev, `<rect x="16" y="16" width="18" height="20" fill="#1f2328"/>`)
	has(t, rev, `fill="#ffffff" textLength="18"`)
	// 60% of 0 and 40% of 255 is 102.
	has(t, Render("\x1b[2;38;2;0;0;0mab", "t", Light), `fill="#666666"`)
	has(t, Render("\x1b[2m\x1b[22mab", "t", Light), `fill="#1f2328"`)
}

func TestWideCharacter(t *testing.T) {
	out := Render("a世b", "t", Dark)
	has(t, out, `textLength="36"`)
	has(t, out, `width="68"`)
	out = Render("世\x1b[41m \x1b[0m", "t", Dark)
	has(t, out, `<rect x="34" y="16" width="9"`)
}

func TestBoxDrawing(t *testing.T) {
	out := Render("╭─╮\n│a│\n╰─╯\n├┼┤┬┴┌┐└┘", "t", Dark)
	if strings.Count(out, "<path ") != 1 {
		t.Errorf("want one path:\n%s", out)
	}
	has(t, out, `M25 26 A4.5 4.5 0 0 0 20.5 30.5`)
	has(t, out, `stroke="#e6edf3" stroke-width="1.2" fill="none"`)
	for _, r := range "╭─╮│╰╯├┼┤┬┴┌┐└┘" {
		if strings.ContainsRune(out, r) {
			t.Errorf("%c drawn as text", r)
		}
	}
	has(t, out, `>a</text>`)
	if got := Pairs("╭─╮ \x1b[31m│\x1b[0m", Dark); len(got) != 0 {
		t.Errorf("box characters in pairs: %v", got)
	}
}

func TestEscaping(t *testing.T) {
	out := Render(`<a & "b">`, `x<y>&"z"`, Dark)
	has(t, out, `&lt;a &amp; &quot;b&quot;&gt;`)
	has(t, out, `<title id="title">x&lt;y&gt;&amp;&quot;z&quot;</title>`)
}

func TestRunSpaces(t *testing.T) {
	out := Render("  ab  cd  ", "t", Dark)
	has(t, out, `x="34" y="31" fill="#e6edf3" textLength="54"`)
	has(t, out, `>ab  cd</text>`)
	if strings.Contains(Render("   ", "t", Dark), "<text") {
		t.Error("spaces drawn")
	}
	// Different colours split the run.
	out = Render("a \x1b[31mb\x1b[0m c", "t", Dark)
	if strings.Count(out, "<text") != 3 {
		t.Errorf("runs:\n%s", out)
	}
}

func TestHyperlink(t *testing.T) {
	out := Render("\x1b]8;;https://example.org\x1b\\link\x1b]8;;\x1b\\ ok", "t", Dark)
	has(t, out, `>link ok</text>`)
	if strings.Contains(out, "example.org") {
		t.Error("url drawn")
	}
}

func TestTabAndStyles(t *testing.T) {
	out := Render("a\tb\r\n\x1b[3;4mi\x1b[4:0m\x1b[23mj", "t", Dark)
	has(t, out, `textLength="81"`)
	has(t, out, `>a       b</text>`)
	has(t, out, `font-style="italic" text-decoration="underline">i</text>`)
	has(t, out, `>j</text>`)
	has(t, Render("\x1b[4:3mu", "t", Dark), `text-decoration="underline"`)
}

func TestSizeAndFinalNewline(t *testing.T) {
	a := Render("ab\ncde\n", "t", Dark)
	has(t, a, `width="59" height="72"`)
	b := Render("ab\ncde", "t", Dark)
	if a != b {
		t.Error("final newline changes the picture")
	}
}

func TestDeterministicAndXML(t *testing.T) {
	frame := "\x1b[31mred\x1b[44m on blue\x1b[0m ╭─╮\n\x1b[32m│ x &│\x1b[0m 世界"
	for _, p := range []Palette{Dark, Light} {
		a, b := Render(frame, "t", p), Render(frame, "t", p)
		if a != b {
			t.Error("not deterministic")
		}
		d := xml.NewDecoder(strings.NewReader(a))
		for {
			_, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("xml: %v\n%s", err, a)
			}
		}
	}
}

func TestBackgroundsMerge(t *testing.T) {
	out := Render("\x1b[42mab\x1b[44mc\x1b[0m", "t", Dark)
	has(t, out, `<rect x="16" y="16" width="18" height="20" fill="#3fb950"/>`)
	has(t, out, `<rect x="34" y="16" width="9" height="20" fill="#58a6ff"/>`)
}

func TestPairs(t *testing.T) {
	got := Pairs("hi \x1b[31mred\x1b[0m \x1b[7mrev\x1b[0m", Dark)
	if len(got) != 3 {
		t.Fatalf("pairs: %v", got)
	}
	if got[0].FG != "#0d1117" || got[0].BG != "#e6edf3" || got[0].Sample != "rev" {
		t.Errorf("first: %+v", got[0])
	}
	if got[2].FG != "#ff7b72" || got[2].Sample != "red" {
		t.Errorf("last: %+v", got[2])
	}
}

func TestRatio(t *testing.T) {
	if r := Ratio("#000000", "#ffffff"); math.Abs(r-21) > 1e-9 {
		t.Errorf("black on white: %v", r)
	}
	if r := Ratio("#ffffff", "#777777"); math.Abs(r-4.48) > 0.01 {
		t.Errorf("777 on white: %v", r)
	}
	if r := Ratio("#123456", "#123456"); r != 1 {
		t.Errorf("same: %v", r)
	}
}

func TestPaletteContrast(t *testing.T) {
	for _, p := range []Palette{Dark, Light} {
		check := func(name, fg string) {
			if r := Ratio(fg, p.Background); r < 4.5 {
				t.Errorf("%s %s: %s on %s is %.2f", p.Name, name, fg, p.Background, r)
			}
		}
		check("foreground", p.Foreground)
		for _, i := range []int{1, 2, 3, 4, 8} {
			check("ansi "+string(rune('0'+i)), p.ANSI[i])
		}
	}
}

func TestBoxLinesJoin(t *testing.T) {
	out := Render("╭──╮\n│  │\n╰──╯", "t", Dark)
	// Top: the arcs run to x=25 and x=43; the line between is one piece.
	has(t, out, "M25 26 L43 26")
	has(t, out, "M25 66 L43 66")
	// Sides: one vertical line each, from arc end to arc end.
	has(t, out, "M20.5 30.5 L20.5 61.5")
	has(t, out, "M47.5 30.5 L47.5 61.5")
	if n := strings.Count(out, " L"); n != 4 {
		t.Errorf("want 4 lines, got %d:\n%s", n, out)
	}
	if n := strings.Count(out, " A4.5 4.5"); n != 4 {
		t.Errorf("want 4 arcs, got %d", n)
	}
}
