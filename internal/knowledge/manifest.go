package knowledge

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// ManifestFile is the path of the manifest in the configuration repository.
const ManifestFile = "argus.yaml"

// Limits and values of the manifest.
const (
	ManifestVersion        = "1"
	MaxManifestDescription = 200
)

// Manifest is argus.yaml. The keys are version (required, must be 1) and description.
type Manifest struct {
	Version     int    `json:"version"`
	Description string `json:"description,omitempty"`
}

// ParseManifest reads argus.yaml. Any key other than version and description is an error.
// The errors name the file and the line.
func ParseManifest(src []byte) (Manifest, error) {
	if len(src) > MaxManifest {
		return Manifest{}, fmt.Errorf("%s: the file is larger than %d KiB", ManifestFile, MaxManifest>>10)
	}
	doc, err := frontmatter.Parse(src)
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	for _, k := range doc.Keys() {
		if k != "version" && k != "description" {
			return Manifest{}, fmt.Errorf("%s: line %d: the key %s is not known, use version and description", ManifestFile, doc.Line(k), shortName(k))
		}
	}
	v, ok := doc.String("version")
	switch {
	case !doc.Has("version"):
		return Manifest{}, errors.New(ManifestFile + ": the key version is required")
	case !ok:
		return Manifest{}, fmt.Errorf("%s: line %d: version must be a single value", ManifestFile, doc.Line("version"))
	case v != ManifestVersion:
		return Manifest{}, fmt.Errorf("%s: line %d: version must be %s", ManifestFile, doc.Line("version"), ManifestVersion)
	}
	m := Manifest{Version: 1}
	if doc.Has("description") {
		d, ok := doc.String("description")
		d = strings.TrimSpace(d)
		switch {
		case !ok:
			return Manifest{}, fmt.Errorf("%s: line %d: description must be a single value", ManifestFile, doc.Line("description"))
		case strings.ContainsAny(d, "\n\r"):
			return Manifest{}, fmt.Errorf("%s: line %d: description must be one line", ManifestFile, doc.Line("description"))
		case utf8.RuneCountInString(d) > MaxManifestDescription:
			return Manifest{}, fmt.Errorf("%s: line %d: description is longer than %d characters", ManifestFile, doc.Line("description"), MaxManifestDescription)
		}
		m.Description = d
	}
	return m, nil
}
