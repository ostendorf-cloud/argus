package precheck

import "testing"

func TestAParsedFileKnowsWhenItIsALinkAndItsTarget(t *testing.T) {
	for _, tc := range []struct {
		name, diff string
		link       bool
		target     string
		shown      bool
	}{
		{"an added link", "diff --git a/l b/l\nnew file mode 120000\nindex 0000000..1111111\n--- /dev/null\n+++ b/l\n@@ -0,0 +1 @@\n+../x\n\\ No newline at end of file\n", true, "../x", true},
		{"a changed link, mode on the index line", "diff --git a/l b/l\nindex 1111111..2222222 120000\n--- a/l\n+++ b/l\n@@ -1 +1 @@\n-../a\n\\ No newline at end of file\n+../b\n\\ No newline at end of file\n", true, "../b", true},
		{"a regular file", "diff --git a/f b/f\nindex 1111111..2222222 100644\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-a\n+b\n", false, "b", true},
		{"an added regular file", "diff --git a/f b/f\nnew file mode 100644\nindex 0000000..1111111\n--- /dev/null\n+++ b/f\n@@ -0,0 +1 @@\n+b\n", false, "b", true},
		{"a link that becomes a file", "diff --git a/l b/l\nold mode 120000\nnew mode 100644\nindex 1111111..2222222\n", false, "", false},
		{"a deleted link", "diff --git a/l b/l\ndeleted file mode 120000\nindex 1111111..0000000\n--- a/l\n+++ /dev/null\n@@ -1 +0,0 @@\n-../x\n\\ No newline at end of file\n", false, "", false},
		{"a renamed link without a diff", "diff --git a/a b/l\nsimilarity index 100%\nrename from a\nrename to l\n", false, "", false},
	} {
		d, err := Parse(tc.diff)
		if err != nil || len(d.Files) != 1 {
			t.Fatalf("%s: %v, %d files", tc.name, err, len(d.Files))
		}
		f := d.Files[0]
		got, shown := f.LinkTarget()
		if f.IsLink() != tc.link || shown != tc.shown || got != tc.target {
			t.Errorf("%s: IsLink %v, target %q (shown %v), want %v, %q (%v)", tc.name, f.IsLink(), got, shown, tc.link, tc.target, tc.shown)
		}
	}
}
