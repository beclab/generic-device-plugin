package platformdevices

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadAudioEndpointSnapshotNormalizesFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "endpoints.json")
	data := `{"schemaVersion":1,"endpoints":[{"id":"capture","adapter":"hci0","address":"80:e4:02:15:90:d0","backend":"PipeWire","sessionManager":"WirePlumber","clientProtocols":["pulse","pipewire","pulse"],"directions":["capture"],"profiles":["headset-head-unit"],"online":true,"selectable":true}]}`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}

	endpoints, err := readAudioEndpointSnapshotAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoints) != 1 {
		t.Fatalf("endpoints = %#v", endpoints)
	}
	endpoint := endpoints[0]
	if endpoint.Address != "80:E4:02:15:90:D0" || endpoint.Backend != "pipewire" || endpoint.SessionManager != "wireplumber" {
		t.Fatalf("endpoint = %#v", endpoint)
	}
	if !slices.Equal(endpoint.ClientProtocols, []string{"pipewire", "pulse"}) {
		t.Fatalf("client protocols = %#v", endpoint.ClientProtocols)
	}
}

func TestReadAudioEndpointSnapshotRejectsUnknownSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "endpoints.json")
	if err := os.WriteFile(path, []byte(`{"schemaVersion":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readAudioEndpointSnapshotAt(path); err == nil {
		t.Fatal("unknown schema was accepted")
	}
}

func TestBuildBluetoothAudioCapabilitiesRequiresMatchedPipeWireEndpoint(t *testing.T) {
	parent := Device{
		UID:              "s-parent",
		ResourceName:     "devices.bytetrade.io/bluetooth-device-s-parent",
		DisplayName:      "Headset",
		Adapter:          "hci0",
		AdapterRef:       "devices.bytetrade.io/bluetooth-s-adapter",
		Address:          "80:E4:02:15:90:D0",
		Connected:        true,
		ServicesResolved: true,
	}
	endpoint := BluetoothAudioEndpoint{
		ID: "capture", Adapter: "hci0", Address: parent.Address,
		Backend: "pipewire", SessionManager: "wireplumber",
		ClientProtocols: []string{"pulse"}, Directions: []string{"capture"}, Profiles: []string{"headset-head-unit"},
		Online: true, Selectable: true,
	}

	devices := buildBluetoothAudioCapabilities([]BluetoothAudioEndpoint{endpoint}, []Device{parent})
	if len(devices) != 1 {
		t.Fatalf("devices = %#v", devices)
	}
	device := devices[0]
	if !strings.HasPrefix(device.ResourceName, "devices.bytetrade.io/audio-bt-s-") || device.ParentRef != parent.ResourceName || device.AdapterRef != parent.AdapterRef {
		t.Fatalf("audio capability = %#v", device)
	}
	if !device.Online || !device.Selectable || device.PluginManaged || device.Transport != "bluetooth" || device.AccessMode != "exclusive" {
		t.Fatalf("audio boundary = %#v", device)
	}
}

func TestBuildBluetoothAudioCapabilitiesSupportsNativePulseAudio(t *testing.T) {
	parent := Device{
		UID: "s-parent", ResourceName: "devices.bytetrade.io/bluetooth-device-s-parent",
		Adapter: "hci0", Address: "80:E4:02:15:90:D0", Connected: true, ServicesResolved: true,
	}
	endpoint := BluetoothAudioEndpoint{
		ID: "capture", Adapter: "hci0", Address: parent.Address,
		Backend: "pulseaudio", SessionManager: "pulseaudio", ClientProtocols: []string{"pulse"},
		Directions: []string{"capture"}, Profiles: []string{"headset-head-unit"}, Online: true, Selectable: true,
	}
	device := buildBluetoothAudioCapabilities([]BluetoothAudioEndpoint{endpoint}, []Device{parent})[0]
	if !device.Selectable || device.Backend != "pulseaudio" || device.SessionManager != "pulseaudio" {
		t.Fatalf("native PulseAudio endpoint = %#v", device)
	}
}

func TestBuildBluetoothAudioCapabilitiesRejectsUnsupportedBackendPair(t *testing.T) {
	parent := Device{
		UID: "s-parent", ResourceName: "devices.bytetrade.io/bluetooth-device-s-parent",
		Adapter: "hci0", Address: "80:E4:02:15:90:D0", Connected: true, ServicesResolved: true,
	}
	for _, endpoint := range []BluetoothAudioEndpoint{
		{ID: "native-pulse-without-owner", Adapter: "hci0", Address: parent.Address, Backend: "pulseaudio", Online: true, Selectable: true},
		{ID: "legacy-pipewire-session", Adapter: "hci0", Address: parent.Address, Backend: "pipewire", SessionManager: "pipewire-media-session", Online: true, Selectable: true},
		{ID: "bluealsa", Adapter: "hci0", Address: parent.Address, Backend: "bluealsa", SessionManager: "bluealsa", Online: true, Selectable: true},
	} {
		device := buildBluetoothAudioCapabilities([]BluetoothAudioEndpoint{endpoint}, []Device{parent})[0]
		if device.Selectable || device.Reason != "unsupportedAudioBackend" {
			t.Fatalf("unsupported endpoint pair was accepted: %#v", device)
		}
	}
}

func TestBuildBluetoothAudioCapabilitiesIgnoresUnmatchedEndpoint(t *testing.T) {
	endpoint := BluetoothAudioEndpoint{ID: "capture", Adapter: "hci0", Address: "80:E4:02:15:90:D0"}
	if devices := buildBluetoothAudioCapabilities([]BluetoothAudioEndpoint{endpoint}, nil); len(devices) != 0 {
		t.Fatalf("unmatched endpoints = %#v", devices)
	}
}
