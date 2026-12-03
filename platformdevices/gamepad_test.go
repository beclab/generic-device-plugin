package platformdevices

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGroupGamepadPathsCombinesInputAndHIDNodes(t *testing.T) {
	parents := map[string]string{
		"/dev/input/event12": "/sys/devices/virtual/misc/uhid/controller-a",
		"/dev/input/event13": "/sys/devices/virtual/misc/uhid/controller-a",
		"/dev/input/js0":     "/sys/devices/virtual/misc/uhid/controller-a",
		"/dev/hidraw3":       "/sys/devices/virtual/misc/uhid/controller-a",
		"/dev/input/event20": "/sys/devices/virtual/misc/uhid/keyboard",
		"/dev/hidraw7":       "/sys/devices/virtual/misc/uhid/keyboard",
	}
	groups := groupGamepadPaths(
		[]string{"/dev/input/event12", "/dev/input/event13", "/dev/input/event20"},
		[]string{"/dev/input/js0"},
		[]string{"/dev/hidraw3", "/dev/hidraw7"},
		func(path string) bool { return path == "/dev/input/event12" },
		func(path string) (string, bool) { parent, ok := parents[path]; return parent, ok },
	)
	if len(groups) != 1 {
		t.Fatalf("gamepad groups = %#v", groups)
	}
	want := []string{"/dev/hidraw3", "/dev/input/event12", "/dev/input/event13", "/dev/input/js0"}
	if !slices.Equal(groups[0].paths, want) {
		t.Fatalf("gamepad paths = %#v, want %#v", groups[0].paths, want)
	}
}

func TestAssociateBluetoothGamepadUsesParentCapabilityIdentity(t *testing.T) {
	parentDirectory := t.TempDir()
	if err := os.WriteFile(filepath.Join(parentDirectory, "uniq"), []byte("80:e4:02:15:90:d0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDirectory, "uevent"), []byte("HID_ID=0005:00001234:00005678\nHID_NAME=BTP-KP20 BFM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	physical := inspectGamepadDevice([]string{"/dev/input/js0", "/dev/hidraw3", "/dev/input/event12"}, parentDirectory)
	if physical.Transport != "bluetooth" || physical.Selectable || physical.PluginManaged {
		t.Fatalf("unassociated Bluetooth gamepad = %#v", physical)
	}
	parent := Device{
		UID:              "s-parent",
		ResourceName:     "devices.bytetrade.io/bluetooth-device-s-parent",
		AdapterRef:       "devices.bytetrade.io/bluetooth-s-adapter",
		Adapter:          "hci0",
		Address:          "80:E4:02:15:90:D0",
		Connected:        true,
		ServicesResolved: true,
	}

	devices := associateBluetoothGamepads([]Device{physical}, []Device{parent})
	if len(devices) != 1 {
		t.Fatalf("devices = %#v", devices)
	}
	device := devices[0]
	if !strings.HasPrefix(device.ResourceName, "devices.bytetrade.io/gamepad-bt-s-") || device.ParentRef != parent.ResourceName || device.AdapterRef != parent.AdapterRef {
		t.Fatalf("associated gamepad = %#v", device)
	}
	if !device.Selectable || !device.Online || device.PluginManaged {
		t.Fatalf("Bluetooth gamepad boundary = %#v", device)
	}
	wantPaths := []string{"/dev/hidraw3", "/dev/input/event12", "/dev/input/js0"}
	if !slices.Equal(device.KernelPaths, wantPaths) {
		t.Fatalf("kernel paths = %#v, want %#v", device.KernelPaths, wantPaths)
	}
	inventory := BuildInventory(devices)
	if len(inventory.Gamepad) != 1 {
		t.Fatalf("gamepad inventory = %#v", inventory)
	}
}

func TestAssociateBluetoothGamepadPreservesDisconnectedCapability(t *testing.T) {
	physical := Device{Type: "gamepad", Transport: "bluetooth", Address: "80:E4:02:15:90:D0", Selectable: false}
	parent := Device{
		UID:          "s-parent",
		ResourceName: "devices.bytetrade.io/bluetooth-device-s-parent",
		AdapterRef:   "devices.bytetrade.io/bluetooth-s-adapter",
		Address:      physical.Address,
		Connected:    false,
	}
	device := associateBluetoothGamepads([]Device{physical}, []Device{parent})[0]
	if device.Online || device.Selectable || device.Reason != "bluetoothDisconnected" {
		t.Fatalf("disconnected gamepad = %#v", device)
	}
}

func TestOlaresVirtualGamepadIsInternal(t *testing.T) {
	if !isOlaresVirtualGamepad("Olares Virtual Gamepad Slot 0") {
		t.Fatal("virtual proxy slot was not recognized")
	}
	if isOlaresVirtualGamepad("Bluetooth Gamepad") {
		t.Fatal("physical gamepad was classified as a proxy slot")
	}
}
