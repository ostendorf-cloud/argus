package frontmatter

import (
	"strings"
	"testing"
)

// hiddenRunes lists every rune the reviews named, plus the edges of each range. The
// characters are built at run time so that none stands in this source file.
func hiddenRunes() []rune {
	list := []rune{
		0x00AD, 0x034F, 0x061C, 0x115F, 0x1160, 0x180E, 0x3164, 0xFFA0, 0xFEFF,
		0x2028, 0x2029, 0x2060, 0x2061, 0x2062, 0x2063, 0x2064, 0x206A, 0x206F,
		0xFFF9, 0xFFFA, 0xFFFB, 0xFFFC, 0xFDD0, 0xFDEF, 0xFFFE, 0xFFFF, 0x1FFFE, 0x10FFFF,
		0xE000, 0xF8FF, 0xF0000, 0x100000, // private use
	}
	for r := rune(0x200B); r <= 0x200F; r++ { // zero width, joiners, direction marks
		list = append(list, r)
	}
	for r := rune(0x202A); r <= 0x202E; r++ { // bidirectional embeddings and overrides
		list = append(list, r)
	}
	for r := rune(0x2066); r <= 0x2069; r++ { // bidirectional isolates
		list = append(list, r)
	}
	for r := rune(0xFE00); r <= 0xFE0F; r++ { // variation selectors
		list = append(list, r)
	}
	for r := rune(0xE0000); r <= 0xE007F; r++ { // tag block
		list = append(list, r)
	}
	list = append(list, 0xE0100, 0xE01EF) // variation selector supplement
	return list
}

func TestBlankRune(t *testing.T) {
	for _, r := range []rune{0x00A0, 0x1680, 0x2000, 0x2003, 0x200A, 0x202F, 0x205F, 0x3000, 0x2800} {
		if !BlankRune(r) {
			t.Errorf("U+%04X must count as blank-looking", r)
		}
		if _, err := Parse([]byte("k: a" + string(r) + "b\n")); err == nil || !strings.Contains(err.Error(), "blank-looking") {
			t.Errorf("U+%04X must be refused in front matter, got %v", r, err)
		}
	}
	// The Hangul fillers are refused as hidden first, so only the predicate is checked.
	for _, r := range []rune{0x3164, 0x115F, 0x1160} {
		if !BlankRune(r) {
			t.Errorf("U+%04X must count as blank-looking", r)
		}
		if _, err := Parse([]byte("k: a" + string(r) + "b\n")); err == nil {
			t.Errorf("U+%04X must be refused in front matter", r)
		}
	}
	for _, r := range []rune{'a', ' ', '\t', '\n', 'ü', '日', 0x2013, 0x1F600} {
		if BlankRune(r) {
			t.Errorf("U+%04X must stay", r)
		}
	}
}

func TestHiddenRune(t *testing.T) {
	for _, r := range hiddenRunes() {
		if !HiddenRune(r) {
			t.Errorf("U+%04X must be hidden", r)
		}
		if ValidText("a" + string(r) + "b") {
			t.Errorf("U+%04X must make text invalid", r)
		}
		_, err := Parse([]byte("k: a" + string(r) + "b\n"))
		if err == nil || !strings.Contains(err.Error(), "invisible or formatting character") && !strings.Contains(err.Error(), "control") {
			t.Errorf("U+%04X must be refused in front matter, got %v", r, err)
		}
	}
	for _, r := range []rune{'a', ' ', '\t', '\n', 'ü', '✓', '日', 0x2013, 0x1F600, 0xE0FF - 0xE000 + 0x0800} {
		if r != '\t' && r != '\n' && (HiddenRune(r) || BlankRune(r)) {
			t.Errorf("U+%04X is plain text and must stay", r)
		}
	}
	// The no-break space is not hidden, but it is blank-looking and refused as such, see TestBlankRune.
	if HiddenRune(0x00A0) || !BlankRune(0x00A0) {
		t.Error("U+00A0 must be blank-looking and not hidden")
	}
}
