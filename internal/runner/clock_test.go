package runner

import (
	"strings"
	"testing"
)

func TestStatusErrorHintsAtTheClockOnlyForAClockSkew(t *testing.T) {
	skew := &statusError{Code: 401, Text: "signature time is 33m0s ahead of the server clock"}
	msg := skew.Error()
	for _, want := range []string{"server answered 401: signature time is 33m0s ahead of the server clock", "clocks of the device and the server differ", "podman machine", "restart the VM"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q: %s", want, msg)
		}
	}
	for _, e := range []*statusError{
		{Code: 401, Text: "signature does not match"},
		{Code: 500, Text: "signature time is 33m0s ahead of the server clock"},
	} {
		if strings.Contains(e.Error(), "clock") && !strings.Contains(e.Text, "clock") {
			t.Errorf("unexpected hint: %s", e.Error())
		}
		if strings.Contains(e.Error(), "restart the VM") {
			t.Errorf("unexpected hint: %s", e.Error())
		}
	}
}
