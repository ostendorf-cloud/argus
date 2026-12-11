package frontmatter

import (
	"strings"
	"testing"
	"time"
)

// TestWorstCaseInputsAreFast reads inputs of the largest allowed size in shapes that could
// make a reader slow: one long line, many short lines, blank lines, deep indentation, a long
// block scalar and a long quoted scalar.
func TestWorstCaseInputsAreFast(t *testing.T) {
	n := MaxHeadBytes
	shapes := map[string]string{
		"one long scalar":    "a: " + strings.Repeat("x", n-4) + "\n",
		"many short keys":    strings.Repeat("a: b\n", n/5),
		"blank lines":        "a: |\n" + strings.Repeat("\n", n-6),
		"block lines":        "a: |\n" + strings.Repeat("  x\n", n/4-2),
		"deep indent":        "a:\n" + strings.Repeat(" ", n-8) + "b: c\n",
		"long quoted":        "a: \"" + strings.Repeat(`\n`, n/2-6) + "\"\n",
		"long single quoted": "a: '" + strings.Repeat("''", n/2-6) + "'\n",
		"list entries":       "steps:\n" + strings.Repeat("  - id: a\n    t: b\n", n/20),
		"unclosed quote":     "a: \"" + strings.Repeat("b", n-8) + "\n",
		"comment lines":      strings.Repeat("# c\n", n/4),
	}
	for name, src := range shapes {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			_, _ = Parse([]byte(src))
			_, _, _, _ = ParseList([]byte(src), "steps", 100)
			_, _, _ = Split([]byte("---\n" + src + "---\nbody\n"))
			if d := time.Since(start); d > time.Second {
				t.Fatalf("takes %v", d)
			}
		})
	}
}
