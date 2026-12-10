// Package frontmatter reads the small YAML subset that Argus accepts in the front matter
// of SKILL.md and decision record files, and in argus.yaml.
//
// The parser is strict on purpose. It reads bytes that other people write, so it rejects
// everything it does not know instead of guessing: tabs, anchors, aliases, tags, flow
// collections, sequences, several documents, duplicate keys and comments after a value.
//
// Accepted:
//   - "key: value" with a plain, single-quoted or double-quoted scalar. A double-quoted
//     scalar knows the escapes \", \\ and \n. A single-quoted scalar knows a doubled
//     single quote.
//   - Block scalars "|" and ">" with an optional "-" or "+" chomping indicator.
//   - One nested level of text to text map, for example "metadata".
//   - Full-line comments that start with "#".
//
// Errors carry a line number and a plain English message. They never repeat the content
// of the file, only the name of a key when that name is short and plain.
package frontmatter

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits of the parser. They apply to the head only, never to the body.
const (
	// MaxHeadBytes is the largest front matter block in bytes.
	MaxHeadBytes = 64 << 10
	// MaxKeys is the largest number of top-level keys.
	MaxKeys = 64
	// MaxMapEntries is the largest number of entries in one nested map.
	MaxMapEntries = 64
	// MaxKeyLen is the longest key in bytes.
	MaxKeyLen = 64
)

// ErrNoFrontMatter is returned by Split when the file does not start with a front matter block.
var ErrNoFrontMatter = errors.New("the file does not start with a front matter block")

// Error is a problem in the front matter. Line counts from 1 inside the head that was
// given to Parse, or inside the file for Split.
type Error struct {
	Line int
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
	}
	return e.Msg
}

func errAt(line int, format string, args ...any) *Error {
	return &Error{Line: line, Msg: fmt.Sprintf(format, args...)}
}

// Split cuts a file into the front matter block and the body. The file must start with a
// line that holds only "---" and the block ends at the next such line. head excludes both
// marker lines. body starts on the line after the closing marker. Both slices point into src.
func Split(src []byte) (head, body []byte, err error) {
	first, rest, ok := cutLine(src)
	if !ok || !isMarker(first) {
		return nil, src, ErrNoFrontMatter
	}
	pos := 0
	for pos < len(rest) {
		if pos > MaxHeadBytes {
			return nil, src, errAt(1, "the front matter is larger than %d KiB", MaxHeadBytes>>10)
		}
		l, next, _ := cutLine(rest[pos:])
		used := len(rest[pos:]) - len(next)
		if isMarker(l) {
			return rest[:pos], rest[pos+used:], nil
		}
		pos += used
	}
	return nil, src, errAt(1, "the front matter is not closed with a line that holds ---")
}

// cutLine returns the first line without its newline and the rest. ok is false for empty input.
func cutLine(b []byte) (line, rest []byte, ok bool) {
	if len(b) == 0 {
		return nil, nil, false
	}
	for i, c := range b {
		if c == '\n' {
			return b[:i], b[i+1:], true
		}
	}
	return b, nil, true
}

func isMarker(line []byte) bool {
	s := strings.TrimRight(string(line), " \r")
	return s == "---"
}

type value struct {
	str   string
	m     map[string]string
	order []string
	isMap bool
	line  int
}

// Doc is a parsed front matter block.
type Doc struct {
	keys []string
	vals map[string]value
}

// Keys returns the top-level keys in the order of the file.
func (d Doc) Keys() []string { return append([]string(nil), d.keys...) }

// Has reports whether the key exists, as a scalar or as a map.
func (d Doc) Has(key string) bool { _, ok := d.vals[key]; return ok }

// String returns the scalar value of a key. ok is false when the key is missing or holds a map.
func (d Doc) String(key string) (string, bool) {
	v, ok := d.vals[key]
	if !ok || v.isMap {
		return "", false
	}
	return v.str, true
}

// Map returns a copy of the nested map of a key. ok is false when the key is missing or holds a scalar.
func (d Doc) Map(key string) (map[string]string, bool) {
	v, ok := d.vals[key]
	if !ok || !v.isMap {
		return nil, false
	}
	m := make(map[string]string, len(v.m))
	for k, s := range v.m {
		m[k] = s
	}
	return m, true
}

// MapKeys returns the keys of a nested map in the order of the file.
func (d Doc) MapKeys(key string) []string {
	v, ok := d.vals[key]
	if !ok || !v.isMap {
		return nil
	}
	return append([]string(nil), v.order...)
}

// Line returns the line of a key, or 0 when the key is missing.
func (d Doc) Line(key string) int { return d.vals[key].line }

// Quote returns s as a double-quoted scalar that Parse reads back unchanged. s must satisfy
// ValidText, otherwise the result may not parse.
func Quote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// ValidText reports whether s can be written with Quote and read back: valid UTF-8, no
// control characters except the line feed, and no Unicode line separators.
func ValidText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r != '\n' && badRune(r) {
			return false
		}
	}
	return true
}

func badRune(r rune) bool {
	return unicode.IsControl(r) || HiddenRune(r) || r == utf8.RuneError
}

// HiddenRune reports whether r is invisible or only formats text, so that it can hide or
// reorder what a reader sees. It is true for:
//   - every character of the Unicode category Cf (zero-width, bidirectional controls,
//     soft hyphen, invisible operators, the byte order mark, the tag characters and more);
//   - private use characters (Co) and noncharacters;
//   - the tag block U+E0000 to U+E007F and the variation selectors U+FE00 to U+FE0F and
//     U+E0100 to U+E01EF;
//   - the invisible fillers that are not Cf: U+034F, U+115F, U+1160, U+3164, U+FFA0, U+180E,
//     U+2028, U+2029 and U+FFF9 to U+FFFC.
//
// Emoji with a variation selector or a joiner are refused with it. The files are plain
// technical text.
func HiddenRune(r rune) bool {
	switch {
	case unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r):
		return true
	case r >= 0xE0000 && r <= 0xE007F, r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF:
		return true
	case r >= 0xFDD0 && r <= 0xFDEF, r&0xFFFE == 0xFFFE && r <= 0x10FFFF:
		return true
	case r >= 0xFFF9 && r <= 0xFFFC:
		return true
	}
	switch r {
	case 0x034F, 0x115F, 0x1160, 0x3164, 0xFFA0, 0x180E, 0x2028, 0x2029:
		return true
	}
	return false
}

// BlankRune reports whether r looks like a space or like nothing but is not the ASCII space:
// every character of the category Zs (no-break space, the spaces of U+2000 to U+200A,
// U+3000 and others), the braille pattern blank U+2800 and the Hangul fillers U+115F, U+1160
// and U+3164. Text that a session reads has no use for them, and they let a line look empty or
// different from what it is.
func BlankRune(r rune) bool {
	switch r {
	case 0x2800, 0x115F, 0x1160, 0x3164:
		return true
	}
	return r != ' ' && unicode.Is(unicode.Zs, r)
}

// ValidKey reports whether s is a key that Parse accepts.
func ValidKey(s string) bool {
	if s == "" || len(s) > MaxKeyLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !letter && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

type parser struct {
	lines []string
	doc   Doc
}

// checkLine refuses tabs, hidden, blank-looking and control characters in one line.
func checkLine(l string, ln int) *Error {
	for _, r := range l {
		switch {
		case r == '\t':
			return errAt(ln, "tabs are not allowed, use spaces")
		case HiddenRune(r):
			return errAt(ln, "invisible or formatting character U+%04X is not allowed", r)
		case BlankRune(r):
			return errAt(ln, "blank-looking character U+%04X is not allowed, use a plain space", r)
		case badRune(r):
			return errAt(ln, "control characters are not allowed")
		}
	}
	return nil
}

// Parse reads the head of a front matter block, or a whole argus.yaml.
func Parse(head []byte) (Doc, error) {
	if len(head) > MaxHeadBytes {
		return Doc{}, errAt(0, "the front matter is larger than %d KiB", MaxHeadBytes>>10)
	}
	if !utf8.Valid(head) {
		return Doc{}, errAt(0, "the text is not valid UTF-8")
	}
	raw := strings.Split(string(head), "\n")
	// A trailing newline leaves one empty element that is no line.
	if n := len(raw); n > 0 && raw[n-1] == "" {
		raw = raw[:n-1]
	}
	p := &parser{lines: make([]string, len(raw))}
	for i, l := range raw {
		l = strings.TrimSuffix(l, "\r")
		if err := checkLine(l, i+1); err != nil {
			return Doc{}, err
		}
		p.lines[i] = l
	}
	p.doc = Doc{vals: map[string]value{}}
	if err := p.run(); err != nil {
		return Doc{}, err
	}
	return p.doc, nil
}

func indentOf(l string) int {
	n := 0
	for n < len(l) && l[n] == ' ' {
		n++
	}
	return n
}

func skippable(l string) bool {
	t := strings.TrimLeft(l, " ")
	return t == "" || t[0] == '#'
}

// next returns the index of the next line from i that is neither blank nor a comment.
func (p *parser) next(i int) int {
	for i < len(p.lines) && skippable(p.lines[i]) {
		i++
	}
	return i
}

func (p *parser) run() error {
	i := p.next(0)
	for i < len(p.lines) {
		l := p.lines[i]
		ln := i + 1
		if indentOf(l) != 0 {
			return errAt(ln, "unexpected indentation")
		}
		if l == "..." || strings.HasPrefix(l, "--- ") || l == "---" {
			return errAt(ln, "document markers and several documents are not supported")
		}
		key, rest, err := splitKey(l, ln)
		if err != nil {
			return err
		}
		if _, dup := p.doc.vals[key]; dup {
			return errAt(ln, "the key %s appears twice", key)
		}
		if len(p.doc.keys) >= MaxKeys {
			return errAt(ln, "more than %d keys", MaxKeys)
		}
		v := value{line: ln}
		if rest == "" {
			j := p.next(i + 1)
			if j < len(p.lines) && indentOf(p.lines[j]) > 0 {
				m, order, end, err := p.nested(j)
				if err != nil {
					return err
				}
				v.isMap, v.m, v.order = true, m, order
				i = p.next(end)
				p.doc.keys = append(p.doc.keys, key)
				p.doc.vals[key] = v
				continue
			}
			i = p.next(i + 1)
			p.doc.keys = append(p.doc.keys, key)
			p.doc.vals[key] = v
			continue
		}
		s, end, err := p.scalar(rest, i, 0)
		if err != nil {
			return err
		}
		v.str = s
		p.doc.keys = append(p.doc.keys, key)
		p.doc.vals[key] = v
		i = p.next(end)
	}
	return nil
}

// nested reads a map whose first entry is on line index start. It returns the index after its last line.
func (p *parser) nested(start int) (map[string]string, []string, int, error) {
	ind := indentOf(p.lines[start])
	m := map[string]string{}
	var order []string
	i := start
	for i < len(p.lines) {
		if skippable(p.lines[i]) {
			i++
			continue
		}
		l := p.lines[i]
		cur := indentOf(l)
		ln := i + 1
		if cur == 0 {
			break
		}
		if cur > ind {
			return nil, nil, 0, errAt(ln, "only one level of nesting is supported")
		}
		if cur < ind {
			return nil, nil, 0, errAt(ln, "the indentation is not consistent")
		}
		key, rest, err := splitKey(l[cur:], ln)
		if err != nil {
			return nil, nil, 0, err
		}
		if _, dup := m[key]; dup {
			return nil, nil, 0, errAt(ln, "the key %s appears twice", key)
		}
		if len(m) >= MaxMapEntries {
			return nil, nil, 0, errAt(ln, "more than %d entries in one map", MaxMapEntries)
		}
		var s string
		end := i + 1
		if rest != "" {
			s, end, err = p.scalar(rest, i, ind)
			if err != nil {
				return nil, nil, 0, err
			}
		}
		m[key] = s
		order = append(order, key)
		i = end
	}
	return m, order, i, nil
}

// splitKey cuts "key: rest". The key must be plain.
func splitKey(l string, ln int) (key, rest string, err error) {
	if l == "-" || strings.HasPrefix(l, "- ") {
		return "", "", errAt(ln, "sequences are not supported")
	}
	idx := strings.IndexByte(l, ':')
	if idx < 0 {
		return "", "", errAt(ln, "expected a line of the form key: value")
	}
	key = l[:idx]
	if !ValidKey(key) {
		if len(key) > 0 && (key[0] == '"' || key[0] == '\'' || key[0] == '[' || key[0] == '{' || key[0] == '&' || key[0] == '*' || key[0] == '!' || key[0] == '?') {
			return "", "", errAt(ln, "this kind of key is not supported, use letters, digits, - and _")
		}
		return "", "", errAt(ln, "a key may only hold letters, digits, - and _ and at most %d characters", MaxKeyLen)
	}
	after := l[idx+1:]
	if after != "" && after[0] != ' ' {
		return "", "", errAt(ln, "a space must follow the colon of the key %s", key)
	}
	return key, strings.TrimRight(strings.TrimLeft(after, " "), " "), nil
}

// scalar reads the value that starts after "key:" on line index i. parent is the indentation
// of the key line, used by block scalars. It returns the value and the index of the next line to read.
func (p *parser) scalar(rest string, i, parent int) (string, int, error) {
	ln := i + 1
	switch rest[0] {
	case '"':
		s, err := doubleQuoted(rest, ln)
		return s, i + 1, err
	case '\'':
		s, err := singleQuoted(rest, ln)
		return s, i + 1, err
	case '|', '>':
		return p.block(rest, i, parent)
	}
	s, err := plain(rest, ln)
	return s, i + 1, err
}

func plain(s string, ln int) (string, error) {
	switch s[0] {
	case '&':
		return "", errAt(ln, "anchors are not supported")
	case '*':
		return "", errAt(ln, "aliases are not supported")
	case '!':
		return "", errAt(ln, "tags are not supported")
	case '[', '{', ']', '}':
		return "", errAt(ln, "flow collections are not supported, write the value as text")
	case '#':
		return "", errAt(ln, "comments after a key are not supported")
	case '%', '@', '`', ',':
		return "", errAt(ln, "the value starts with a character that needs quotes")
	}
	if s == "-" || strings.HasPrefix(s, "- ") {
		return "", errAt(ln, "sequences are not supported")
	}
	if s == "?" || strings.HasPrefix(s, "? ") {
		return "", errAt(ln, "complex keys are not supported")
	}
	if strings.Contains(s, " #") {
		return "", errAt(ln, "comments after a value are not supported, put the value in quotes")
	}
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") {
		return "", errAt(ln, "a colon in a plain value is not supported, put the value in quotes")
	}
	return s, nil
}

func doubleQuoted(s string, ln int) (string, error) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			i++
			if i >= len(s) {
				return "", errAt(ln, "the quoted value is not closed")
			}
			switch s[i] {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case 'n':
				b.WriteByte('\n')
			default:
				return "", errAt(ln, `only the escapes \", \\ and \n are supported`)
			}
		case '"':
			return b.String(), afterQuote(s[i+1:], ln)
		default:
			b.WriteByte(c)
		}
	}
	return "", errAt(ln, "the quoted value is not closed on this line")
}

func singleQuoted(s string, ln int) (string, error) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] != '\'' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == '\'' {
			b.WriteByte('\'')
			i++
			continue
		}
		return b.String(), afterQuote(s[i+1:], ln)
	}
	return "", errAt(ln, "the quoted value is not closed on this line")
}

func afterQuote(rest string, ln int) error {
	t := strings.TrimLeft(rest, " ")
	if t == "" {
		return nil
	}
	if t[0] == '#' {
		return errAt(ln, "comments after a value are not supported")
	}
	return errAt(ln, "unexpected text after the closing quote")
}

// block reads a block scalar. header is the text after "key:" and starts with | or >.
func (p *parser) block(header string, i, parent int) (string, int, error) {
	ln := i + 1
	folded := header[0] == '>'
	chomp := byte(0)
	switch h := header[1:]; h {
	case "":
	case "-", "+":
		chomp = h[0]
	default:
		return "", 0, errAt(ln, "a block scalar header may only hold | or > and - or +")
	}
	// Find the indentation of the content from the first line that is not blank.
	j := i + 1
	for j < len(p.lines) && strings.TrimLeft(p.lines[j], " ") == "" {
		j++
	}
	var lines []string
	end := i + 1
	if j < len(p.lines) && indentOf(p.lines[j]) > parent {
		ind := indentOf(p.lines[j])
		k := i + 1
		for ; k < len(p.lines); k++ {
			l := p.lines[k]
			if strings.TrimLeft(l, " ") == "" {
				lines = append(lines, "")
				continue
			}
			if indentOf(l) < ind {
				break
			}
			lines = append(lines, l[ind:])
		}
		// Blank lines before the break belong to the block as trailing lines.
		end = k
	}
	trail := 0
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
		trail++
	}
	if len(lines) == 0 {
		if chomp == '+' {
			return strings.Repeat("\n", trail), end, nil
		}
		return "", end, nil
	}
	var text string
	if folded {
		text = fold(lines)
	} else {
		text = strings.Join(lines, "\n")
	}
	switch chomp {
	case '-':
	case '+':
		text += "\n" + strings.Repeat("\n", trail)
	default:
		text += "\n"
	}
	return text, end, nil
}

func fold(lines []string) string {
	var b strings.Builder
	blank := 0
	prevIndented := false
	started := false
	for _, l := range lines {
		if l == "" {
			blank++
			continue
		}
		indented := l[0] == ' '
		if started {
			switch {
			case indented || prevIndented:
				b.WriteString("\n" + strings.Repeat("\n", blank))
			case blank > 0:
				b.WriteString(strings.Repeat("\n", blank))
			default:
				b.WriteByte(' ')
			}
		} else {
			b.WriteString(strings.Repeat("\n", blank))
		}
		b.WriteString(l)
		started, prevIndented, blank = true, indented, 0
	}
	return b.String()
}
