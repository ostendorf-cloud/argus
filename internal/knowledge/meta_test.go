package knowledge

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseMeta(t *testing.T) {
	tests := []struct {
		name    string
		in      map[string]string
		want    Meta
		wantErr string
	}{
		{name: "empty", in: nil, want: Meta{}},
		{name: "other keys pass through", in: map[string]string{"author": "x", "version": "1.0"}, want: Meta{}},
		{name: "paths", in: map[string]string{MetaPaths: "docs/**, *.md ,internal/?x"}, want: Meta{Paths: []string{"docs/**", "*.md", "internal/?x"}}},
		{name: "paths drop duplicates", in: map[string]string{MetaPaths: "a,b,a"}, want: Meta{Paths: []string{"a", "b"}}},
		{name: "empty paths", in: map[string]string{MetaPaths: "  "}, want: Meta{}},
		{name: "tags", in: map[string]string{MetaTags: "go, ci-cd,k8s"}, want: Meta{Tags: []string{"go", "ci-cd", "k8s"}}},
		{name: "ci job", in: map[string]string{MetaCIJob: " lint "}, want: Meta{CIJob: "lint"}},
		{name: "all", in: map[string]string{MetaPaths: "a", MetaTags: "b", MetaCIJob: "c", "x": "y"}, want: Meta{Paths: []string{"a"}, Tags: []string{"b"}, CIJob: "c"}},

		{name: "unknown argus key", in: map[string]string{"argus-scope": "global"}, wantErr: "argus-scope"},
		{name: "unknown argus key with odd name", in: map[string]string{"argus-" + strings.Repeat("x", 80): "1"}, wantErr: "unreadable"},
		{name: "empty path entry", in: map[string]string{MetaPaths: "a,,b"}, wantErr: "empty entry"},
		{name: "too many paths", in: map[string]string{MetaPaths: strings.TrimSuffix(strings.Repeat("a,", 0)+joinN("p", MaxMetaPaths+1), ",")}, wantErr: "more than 20"},
		{name: "path too long", in: map[string]string{MetaPaths: strings.Repeat("a", MaxGlobLen+1)}, wantErr: "too long"},
		{name: "absolute path", in: map[string]string{MetaPaths: "/etc/passwd"}, wantErr: "relative"},
		{name: "parent path", in: map[string]string{MetaPaths: "../x"}, wantErr: "parent directory"},
		{name: "bracket path", in: map[string]string{MetaPaths: "a[0-9]"}, wantErr: "wildcards"},
		{name: "multi line paths", in: map[string]string{MetaPaths: "a\nb"}, wantErr: "one line"},
		{name: "too many tags", in: map[string]string{MetaTags: joinN("t", MaxMetaTags+1)}, wantErr: "more than 10"},
		{name: "upper case tag", in: map[string]string{MetaTags: "Go"}, wantErr: "lower case"},
		{name: "tag with leading hyphen", in: map[string]string{MetaTags: "-a"}, wantErr: "lower case"},
		{name: "tag too long", in: map[string]string{MetaTags: strings.Repeat("a", 33)}, wantErr: "32"},
		{name: "ci job too long", in: map[string]string{MetaCIJob: strings.Repeat("a", MaxCIJob+1)}, wantErr: "longer than 100"},
		{name: "ci job multi line", in: map[string]string{MetaCIJob: "a\nb"}, wantErr: "one line"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMeta(tc.in)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// joinN returns "p1,p2,...,pN".
func joinN(prefix string, n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = prefix + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	return strings.Join(parts, ",")
}

func TestParseMetaIsDeterministic(t *testing.T) {
	in := map[string]string{"argus-zzz": "1", "argus-aaa": "2"}
	first := ""
	for i := 0; i < 20; i++ {
		_, err := ParseMeta(in)
		if err == nil {
			t.Fatal("must fail")
		}
		if first == "" {
			first = err.Error()
		}
		if err.Error() != first {
			t.Fatalf("the error changes between calls: %q and %q", first, err)
		}
	}
	if !strings.Contains(first, "argus-aaa") {
		t.Fatalf("the sorted first key is reported, got %q", first)
	}
}
