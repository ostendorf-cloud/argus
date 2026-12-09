package knowledge

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// checkText checks text that a session reads: AGENTS.md, the body of a SKILL.md and every
// supporting text file. It must be valid UTF-8 without NUL, without control characters
// other than tab, line feed and carriage return, and without characters that hide or
// reorder text: bidirectional controls and zero-width characters, and without blank-looking
// characters other than the plain space, such as the no-break space. line is the line of the
// first violation, or 0 when the problem is the encoding as a whole.
//
// base is the number of lines that come before b in the file, so the line in the message
// is a line of the file.
func checkText(b []byte, base int) (line int, msg string) {
	if !utf8.Valid(b) {
		return 0, "the file is not valid UTF-8"
	}
	n := base + 1
	for _, r := range string(b) {
		switch {
		case r == '\n':
			n++
		case r == '\t' || r == '\r':
		case unicode.IsControl(r):
			return n, fmt.Sprintf("control character U+%04X at line %d", r, n)
		case frontmatter.HiddenRune(r):
			return n, fmt.Sprintf("invisible or formatting character U+%04X at line %d", r, n)
		case frontmatter.BlankRune(r):
			return n, fmt.Sprintf("blank-looking character U+%04X at line %d, use a plain space", r, n)
		}
	}
	return 0, ""
}

// isBinary reports whether a file holds a NUL byte or is not valid UTF-8. Binary files are
// not supported in this version: every file of a skill, a hook directory or the records
// must be text, so that a session never reads a file that no check has seen.
func isBinary(b []byte) bool {
	return bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b)
}

const binaryMessage = "binary files are not supported yet, the file must be UTF-8 text"

// checkTextFile is the check of a file that must be text: not binary, then checkText.
func checkTextFile(b []byte) (line int, msg string) {
	if isBinary(b) {
		return 0, binaryMessage
	}
	return checkText(b, 0)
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
		// A segment starts with a letter or a digit. So there is no dot file, no ".git"
		// and no name that a command would read as an option, such as "-rf".
		if seg == "" || !isAlnum(seg[0]) {
			return false
		}
	}
	return true
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
