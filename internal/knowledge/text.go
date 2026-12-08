package knowledge

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// checkText checks text that a session reads: AGENTS.md, the body of a SKILL.md and every
// supporting text file. It must be valid UTF-8 without NUL, without control characters
// other than tab, line feed and carriage return, and without characters that hide or
// reorder text: bidirectional controls and zero-width characters. line is the line of the
// first violation, or 0 when the problem is the encoding as a whole.
func checkText(b []byte) (line int, msg string) {
	if !utf8.Valid(b) {
		return 0, "the file is not valid UTF-8"
	}
	line = 1
	for _, r := range string(b) {
		switch {
		case r == '\n':
			line++
		case r == '\t' || r == '\r':
		case unicode.IsControl(r):
			return line, "the file holds a control character"
		case frontmatter.HiddenRune(r):
			return line, "the file holds a character that hides or reorders text"
		}
	}
	return 0, ""
}

// isBinary reports whether a supporting file is treated as binary: it holds a NUL byte or
// is not valid UTF-8. A binary file is only stored under its size cap and is never rendered.
func isBinary(b []byte) bool {
	return bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b)
}

// safePath reports whether every byte of a relative path is a letter, a digit, '.', '_',
// '-' or the separator '/', and no segment is empty, "." or "..". This is the only form
// accepted for names inside the indexed folders. It keeps out control characters, shell
// metacharacters, spaces and everything that is not ASCII, so two names cannot meet on a
// file system that folds case or normalises Unicode.
func safePath(p string) bool {
	if p == "" {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		digit := c >= '0' && c <= '9'
		if !letter && !digit && c != '.' && c != '_' && c != '-' && c != '/' {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}
