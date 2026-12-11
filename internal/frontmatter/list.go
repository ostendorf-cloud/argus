package frontmatter

import (
	"strings"
	"unicode/utf8"
)

// Item is one entry of a list of maps. Its keys and values are read by the same rules as the
// keys of a Doc. Line returns the line in the whole file.
type Item struct {
	Doc
	// Start is the line of the dash, counted from 1 in the whole file.
	Start int
}

// Line returns the line of a key in the whole file, or 0 when the key is missing.
func (i Item) Line(key string) int {
	l := i.Doc.Line(key)
	if l == 0 {
		return 0
	}
	return i.Start + l - 1
}

// ParseList reads a document in which the last top-level key, listKey, holds a list of maps:
//
//	version: 1
//	steps:
//	  - id: a
//	    brief: |
//	      text
//	  - id: b
//
// Every key before listKey is read like Parse reads it and goes to head. Every entry of the
// list is read as a map with the same rules. Nothing may follow the list. A list entry that
// is not a map, a list inside an entry and a second level of nesting are errors. At most
// maxItems entries are read. found is false when the key is missing, and the whole text is
// then read as head.
func ParseList(src []byte, listKey string, maxItems int) (head Doc, items []Item, found bool, err error) {
	if len(src) > MaxHeadBytes*4 {
		return Doc{}, nil, false, errAt(0, "the file is larger than %d KiB", MaxHeadBytes*4>>10)
	}
	if !utf8.Valid(src) {
		return Doc{}, nil, false, errAt(0, "the text is not valid UTF-8")
	}
	raw := strings.Split(string(src), "\n")
	if n := len(raw); n > 0 && raw[n-1] == "" {
		raw = raw[:n-1]
	}
	for i := range raw {
		raw[i] = strings.TrimSuffix(raw[i], "\r")
		// Every line is checked, also a comment outside an entry.
		if cerr := checkLine(raw[i], i+1); cerr != nil {
			return Doc{}, nil, false, cerr
		}
	}
	at := -1
	for i, l := range raw {
		if strings.TrimRight(l, " ") == listKey+":" {
			at = i
			break
		}
	}
	if at < 0 {
		head, err = Parse(src)
		return head, nil, false, err
	}
	head, err = Parse([]byte(strings.Join(raw[:at], "\n")))
	if err != nil {
		return Doc{}, nil, true, err
	}
	// The lines of the list, with the index in the file.
	ind := -1
	var cur []string
	start := 0
	flush := func() error {
		if cur == nil {
			return nil
		}
		d, perr := Parse([]byte(strings.Join(cur, "\n")))
		if perr != nil {
			if e, ok := perr.(*Error); ok && e.Line > 0 {
				return errAt(start+e.Line-1, "%s", e.Msg)
			}
			return perr
		}
		items = append(items, Item{Doc: d, Start: start})
		cur = nil
		return nil
	}
	for i := at + 1; i < len(raw); i++ {
		l := raw[i]
		ln := i + 1
		if strings.TrimLeft(l, " ") == "" {
			if cur != nil {
				cur = append(cur, "")
			}
			continue
		}
		cin := indentOf(l)
		// A full-line comment outside an entry. Inside an entry the line may be text of a
		// block scalar and goes to the entry.
		if l[cin] == '#' && (ind < 0 || cin < ind+2) {
			if cur != nil {
				cur = append(cur, "")
			}
			continue
		}
		if cin == 0 {
			return Doc{}, nil, true, errAt(ln, "nothing may follow the list %s, put %s last", listKey, listKey)
		}
		rest := l[cin:]
		isDash := rest == "-" || strings.HasPrefix(rest, "- ")
		if ind < 0 {
			if !isDash {
				return Doc{}, nil, true, errAt(ln, "the list %s must hold entries that start with a dash", listKey)
			}
			ind = cin
		}
		if isDash && cin == ind {
			if err := flush(); err != nil {
				return Doc{}, nil, true, err
			}
			if len(items) >= maxItems {
				return Doc{}, nil, true, errAt(ln, "the list %s has more than %d entries", listKey, maxItems)
			}
			if len(rest) < 3 || rest[1] != ' ' || rest[2] == ' ' {
				return Doc{}, nil, true, errAt(ln, "an entry of %s must start with one space and a key after its dash", listKey)
			}
			body := rest[2:]
			start = ln
			cur = []string{body}
			continue
		}
		if cin < ind+2 {
			return Doc{}, nil, true, errAt(ln, "the indentation of the list %s is not consistent, indent the keys of an entry by two spaces after the dash", listKey)
		}
		cur = append(cur, l[ind+2:])
	}
	if err := flush(); err != nil {
		return Doc{}, nil, true, err
	}
	return head, items, true, nil
}
