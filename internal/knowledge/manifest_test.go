package knowledge

import (
	"strings"
	"testing"
)

func TestParseManifest(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    Manifest
		wantErr string
	}{
		{name: "version only", src: "version: 1\n", want: Manifest{Version: 1}},
		{name: "quoted version", src: "version: \"1\"\n", want: Manifest{Version: 1}},
		{name: "with description", src: "version: 1\ndescription: My configuration\n", want: Manifest{Version: 1, Description: "My configuration"}},
		{name: "comments", src: "# top\nversion: 1 \n\n", want: Manifest{Version: 1}},

		{name: "empty", src: "", wantErr: "version is required"},
		{name: "missing version", src: "description: x\n", wantErr: "version is required"},
		{name: "wrong version", src: "version: 2\n", wantErr: "line 1: version must be 1"},
		{name: "version as map", src: "version:\n  a: b\n", wantErr: "single value"},
		{name: "unknown key", src: "version: 1\nname: x\n", wantErr: "line 2: the key name is not known"},
		{name: "unknown key with odd name", src: "version: 1\n" + strings.Repeat("k", 50) + ": x\n", wantErr: "unreadable"},
		{name: "multi line description", src: "version: 1\ndescription: |\n  a\n  b\n", wantErr: "one line"},
		{name: "long description", src: "version: 1\ndescription: " + strings.Repeat("a", MaxManifestDescription+1) + "\n", wantErr: "longer than 200"},
		{name: "parse error carries file and line", src: "version: 1\nbad line\n", wantErr: "argus.yaml: line 2:"},
		{name: "document marker", src: "---\nversion: 1\n", wantErr: "document"},
		{name: "duplicate key", src: "version: 1\nversion: 1\n", wantErr: "twice"},
		{name: "too large", src: "version: 1\ndescription: " + strings.Repeat("a", MaxManifest) + "\n", wantErr: "larger than 8 KiB"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseManifest([]byte(tc.src))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
				}
				if !strings.HasPrefix(err.Error(), "argus.yaml") {
					t.Fatalf("the error does not name the file: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
