package runner

import (
	"io"
	"strings"
	"testing"
)

func TestServiceDefinitionsCarryTheLogSettings(t *testing.T) {
	spec := ServiceSpec{Binary: "/usr/bin/argus-runner", StateDir: "/home/u/.config/argus", Path: "/usr/bin",
		LogFormat: "text", LogLevel: "debug"}
	plist := LaunchdPlist(spec)
	for _, want := range []string{
		"<key>ARGUS_LOG_FORMAT</key>\n\t\t<string>text</string>",
		"<key>ARGUS_LOG_LEVEL</key>\n\t\t<string>debug</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist lacks %q:\n%s", want, plist)
		}
	}
	unit, err := SystemdUnit(spec)
	if err != nil || !strings.Contains(unit, `Environment="ARGUS_LOG_FORMAT=text"`+"\n") ||
		!strings.Contains(unit, `Environment="ARGUS_LOG_LEVEL=debug"`+"\n") {
		t.Fatalf("unit = %v\n%s", err, unit)
	}

	// Unset, the definitions carry neither variable, so the defaults of the binary apply.
	spec.LogFormat, spec.LogLevel = "", ""
	plain := LaunchdPlist(spec)
	unit, _ = SystemdUnit(spec)
	if strings.Contains(plain, "ARGUS_LOG_") || strings.Contains(unit, "ARGUS_LOG_") {
		t.Fatal("an unset log setting is in the service definition")
	}
}

func TestNewServiceTakesTheLogSettingsAndRejectsBadOnes(t *testing.T) {
	t.Setenv("ARGUS_LOG_FORMAT", " text ")
	t.Setenv("ARGUS_LOG_LEVEL", "warn")
	s, err := NewService(t.TempDir(), io.Discard)
	if err != nil || s.Spec.LogFormat != "text" || s.Spec.LogLevel != "warn" {
		t.Fatalf("service = %+v, %v", s.Spec, err)
	}
	t.Setenv("ARGUS_LOG_FORMAT", "yaml")
	if _, err := NewService(t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), "ARGUS_LOG_FORMAT") {
		t.Fatalf("a bad format gave %v", err)
	}
}
