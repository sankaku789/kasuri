package harness

import "testing"

func TestUnsupportedPiCriticalInteractionIsNotANotice(t *testing.T) {
	raw := Object{"type": "extension_ui_request", "method": "future-approval", "id": "fixture", "isSafetyCritical": true}
	events := normalizePi(raw)
	if len(events) != 1 || events[0].Kind != "unsupported_interaction" || StringAt(events[0].Data, "id") != "fixture" {
		t.Fatalf("unexpected normalized event: %+v", events)
	}
	raw["isSafetyCritical"] = false
	if events = normalizePi(raw); len(events) != 1 || events[0].Kind != "notice" {
		t.Fatalf("expected generic notice: %+v", events)
	}
}
