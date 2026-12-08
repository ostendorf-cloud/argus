package runner

import (
	"strings"
	"testing"
)

func TestScrubRemovesTheGivenTokenAndTheShapeOfEveryGitHubToken(t *testing.T) {
	given := "plain-token-without-prefix"
	for name, text := range map[string]string{
		"given":               "fatal: bad credentials " + given,
		"given in basic":      "Authorization: basic " + basicAuth(given),
		"classic":             "remote: ghp_FAKEfakeFAKEfake1234567890 rejected",
		"fine-grained":        "url https://x-access-token:github_pat_FAKE_fake_FAKE_fake_1234567890@github.com/o/r",
		"oauth":               "token=gho_FAKEfakeFAKEfake1234567890.",
		"user to server":      "ghu_FAKEfakeFAKEfake1234567890",
		"refresh":             "(ghr_FAKEfakeFAKEfake1234567890)",
		"installation":        "ghs_FAKEfakeFAKEfake1234567890",
		"two in one line":     "a ghp_FAKEfakeFAKEfake1234567890 b gho_FAKEfakeFAKEfake1234567890 c",
		"after an equal sign": "GITHUB_TOKEN=ghp_FAKEfakeFAKEfake1234567890",
	} {
		got := scrub(text, given)
		for _, leak := range []string{given, basicAuth(given), "FAKE", "ghp_", "gho_", "ghu_", "ghr_", "ghs_", "github_pat_"} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: %q is left in %q", name, leak, got)
			}
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("%s: nothing was redacted: %q", name, got)
		}
	}
	// Text that only looks similar stays.
	for _, text := range []string{"ghp_short", "a word like ghosts_and ghp", "github_pat_", "highlight_ghp_x"} {
		if got := scrub(text); got != text {
			t.Errorf("scrub(%q) = %q", text, got)
		}
	}
}
