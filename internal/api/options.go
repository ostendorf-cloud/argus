package api

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits of the options of a question. The agent CLI, the runner and the server check them
// with CleanOptions.
const (
	// MinOptions and MaxOptions bound the number of options of a question.
	MinOptions = 2
	MaxOptions = 6
	// MaxOptionRunes is the longest option in characters.
	MaxOptionRunes = 200
)

// CleanOptions checks the options of a question and returns them in their clean form. What a
// session writes is untrusted, so every layer calls it. An option is one line: line breaks and
// tabs become spaces, other control characters and direction marks go, and runs of white space
// shrink to one space. recommend is the 1-based index of the recommended option, or 0 for none.
// A question without options is fine, and recommend must be 0 then.
func CleanOptions(options []string, recommend int) ([]string, int, error) {
	if len(options) == 0 {
		if recommend != 0 {
			return nil, 0, errors.New("a recommendation needs options")
		}
		return nil, 0, nil
	}
	if len(options) < MinOptions || len(options) > MaxOptions {
		return nil, 0, fmt.Errorf("a question has %d to %d options, got %d", MinOptions, MaxOptions, len(options))
	}
	if recommend < 0 || recommend > len(options) {
		return nil, 0, fmt.Errorf("the recommendation %d is not an option number from 1 to %d", recommend, len(options))
	}
	out := make([]string, 0, len(options))
	seen := map[string]bool{}
	for i, o := range options {
		c := cleanOption(o)
		if c == "" {
			return nil, 0, fmt.Errorf("option %d is empty", i+1)
		}
		if n := utf8.RuneCountInString(c); n > MaxOptionRunes {
			return nil, 0, fmt.Errorf("option %d has %d characters, the limit is %d", i+1, n, MaxOptionRunes)
		}
		key := strings.ToLower(c)
		if seen[key] {
			return nil, 0, fmt.Errorf("option %d repeats an earlier option", i+1)
		}
		seen[key] = true
		out = append(out, c)
	}
	return out, recommend, nil
}

func cleanOption(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == 0x2028 || r == 0x2029:
			return ' '
		case unicode.IsControl(r) || r == utf8.RuneError || isBidiControl(r):
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// isBidiControl reports whether r changes the direction text is shown in.
func isBidiControl(r rune) bool {
	return r == 0x061C || r == 0x200E || r == 0x200F || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// CardOption is one answer a card offers.
type CardOption struct {
	// Key is set on the options of a card the server opens itself, such as continue, cancel
	// or recheck. The web app translates it. It is empty on the options of a session.
	Key string `json:"key,omitempty"`
	// Label is the text of the option. Choosing it answers the card with this text.
	Label string `json:"label"`
}
