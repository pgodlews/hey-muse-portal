package muse

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// A call's admission is the SDK's (voice_call.py and protocols/DEVICE.md): no device class, which
// makes Muse drop a call's opening words, and the Portal's time zone when it has a name.
func TestACallNamesNoDeviceClassAndTheTimeZone(t *testing.T) {
	for zone, sent := range map[string]bool{
		"Europe/London":                  true,
		"America/Argentina/Buenos_Aires": true,
		"Etc/GMT+5":                      true,
		"":                               false,
		"GMT+01:00":                      false, // Android's name for a bare offset
		"Europe/Lon\"don":                false,
	} {
		h, _ := online(t, func(_ *harness, _ *State, cfg *Config) {
			cfg.TimeZone = func() string { return zone }
		})
		k, err := h.client.Call(context.Background(), CallOptions{}, CallEvents{})
		if err != nil {
			t.Fatal(err)
		}
		records := receive(t, h.vm().calls, "the call")
		want := map[string]any{
			"type": "hatch.voice.call.start", "call_id": k.id, "device_id": "homelink-a1b2c3",
			"call_media_type": "audio", "proactive_greeting_enabled": false,
		}
		if sent {
			want["timezone"] = zone
		}
		if !reflect.DeepEqual(records[0], want) {
			t.Errorf("%q: admission = %v, want %v", zone, records[0], want)
		}
		if offer := map[string]any{"type": "hatch.voice.capability.offer", "end_call_stop": 1.0}; len(records) != 2 || !reflect.DeepEqual(records[1], offer) {
			t.Errorf("%q: after the admission came %v", zone, records[1:])
		}
		k.HangUp()
		<-k.Done()
		h.cancel()
	}
}

// The video JOIN is the SDK's video_call.py's, which names neither a class nor a zone.
func TestAVideoCallNamesNoDeviceClass(t *testing.T) {
	h, _ := online(t, func(_ *harness, _ *State, cfg *Config) {
		cfg.TimeZone = func() string { return "Europe/London" }
	})
	if _, err := h.client.VideoCall(context.Background(), CallOptions{}, VideoEvents{}); !errors.Is(err, ErrCallDeclined) {
		t.Fatalf("the fake refuses every JOIN, and the call ended with %v", err)
	}
	join := receive(t, h.vm().joins, "the JOIN")
	if id, _ := join["call_id"].(string); id == "" {
		t.Error("the JOIN has no call id")
	}
	if payload, _ := join["payload_b64"].(string); payload == "" {
		t.Error("the JOIN has no payload")
	}
	delete(join, "call_id")
	delete(join, "payload_b64")
	want := map[string]any{
		"call_media_type": "video", "device_id": "homelink-a1b2c3",
		"proactive_greeting_enabled": false, "enable_media_to_cosmos": false,
	}
	if !reflect.DeepEqual(join, want) {
		t.Errorf("JOIN = %v, want %v", join, want)
	}
}
