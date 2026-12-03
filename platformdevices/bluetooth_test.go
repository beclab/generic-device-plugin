package platformdevices

import (
	"slices"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestParseBlueZManagedObjectsSeparatesAdaptersAndPeripherals(t *testing.T) {
	objects := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		"/org/bluez/hci0": {
			blueZAdapterInterface: {
				"Alias":   dbus.MakeVariant("Host Bluetooth"),
				"Address": dbus.MakeVariant("98:fe:3e:6a:4c:5c"),
			},
		},
		"/org/bluez/hci0/dev_80_E4_02_15_90_D0": {
			blueZDeviceInterface: {
				"Adapter":          dbus.MakeVariant(dbus.ObjectPath("/org/bluez/hci0")),
				"Alias":            dbus.MakeVariant("BTP-KP20 BFM"),
				"Address":          dbus.MakeVariant("80:e4:02:15:90:d0"),
				"AddressType":      dbus.MakeVariant("public"),
				"Paired":           dbus.MakeVariant(true),
				"Connected":        dbus.MakeVariant(true),
				"Trusted":          dbus.MakeVariant(false),
				"ServicesResolved": dbus.MakeVariant(true),
				"UUIDs":            dbus.MakeVariant([]string{"00001812-0000-1000-8000-00805f9b34fb", "00001800-0000-1000-8000-00805f9b34fb"}),
			},
		},
	}

	snapshot := parseBlueZManagedObjects(objects)
	if got := snapshot.adapters["hci0"]; got.Name != "Host Bluetooth" || got.Address != "98:FE:3E:6A:4C:5C" {
		t.Fatalf("adapter metadata = %#v", got)
	}
	if len(snapshot.peripherals) != 1 {
		t.Fatalf("peripherals = %#v", snapshot.peripherals)
	}
	peripheral := snapshot.peripherals[0]
	if peripheral.Adapter != "hci0" || peripheral.Address != "80:E4:02:15:90:D0" || !peripheral.ServicesResolved {
		t.Fatalf("peripheral metadata = %#v", peripheral)
	}
	wantUUIDs := []string{"00001800-0000-1000-8000-00805f9b34fb", "00001812-0000-1000-8000-00805f9b34fb"}
	if !slices.Equal(peripheral.UUIDs, wantUUIDs) {
		t.Fatalf("UUIDs = %#v, want %#v", peripheral.UUIDs, wantUUIDs)
	}
}

func TestBuildBluetoothPeripheralsUsesAdapterAndIdentityAddress(t *testing.T) {
	adapter := Device{
		UID:          "s-adapter",
		ResourceName: "devices.bytetrade.io/bluetooth-s-adapter",
		Adapter:      "hci0",
		physicalPath: "/sys/devices/adapter",
	}
	metadata := []bluetoothPeripheralMetadata{{
		Adapter: "hci0", Name: "Headset", Address: "80:E4:02:15:90:D0", AddressType: "public",
		Paired: true, Connected: true, ServicesResolved: true,
		UUIDs: []string{"b", "a", "a"},
	}}

	devices := buildBluetoothPeripherals(metadata, []Device{adapter})
	if len(devices) != 1 {
		t.Fatalf("devices = %#v", devices)
	}
	device := devices[0]
	if !strings.HasPrefix(device.UID, "s-") || !strings.HasPrefix(device.ResourceName, "devices.bytetrade.io/bluetooth-device-s-") {
		t.Fatalf("stable identity = %#v", device)
	}
	if device.AdapterRef != adapter.ResourceName || device.Selectable || device.PluginManaged {
		t.Fatalf("peripheral ownership = %#v", device)
	}
	inventory := BuildInventory(devices)
	if len(inventory.BluetoothDevices) != 1 || !slices.Equal(inventory.BluetoothDevices[0].UUIDs, []string{"a", "b"}) {
		t.Fatalf("inventory = %#v", inventory)
	}
}

func TestBuildBluetoothPeripheralsMarksUnpairedRandomAddressUnstable(t *testing.T) {
	adapter := Device{UID: "s-adapter", ResourceName: "devices.bytetrade.io/bluetooth-s-adapter", Adapter: "hci0"}
	devices := buildBluetoothPeripherals([]bluetoothPeripheralMetadata{{
		Adapter: "hci0", Address: "40:11:22:33:44:55", AddressType: "random",
	}}, []Device{adapter})
	if len(devices) != 1 || !strings.HasPrefix(devices[0].UID, "p-") || !devices[0].IdentityUnstable {
		t.Fatalf("random peripheral = %#v", devices)
	}
}

func TestNormalizeDeviceSortsAndDeduplicatesDynamicFields(t *testing.T) {
	device := normalizeDevice(Device{
		KernelPaths:     []string{"/dev/z", "/dev/a", "/dev/a"},
		ClientProtocols: []string{"pulse", "pipewire", "pulse"},
		Directions:      []string{"playback", "capture"},
		Profiles:        []string{"hfp", "a2dp", "hfp"},
		UUIDs:           []string{"b", "a"},
	})
	if !slices.Equal(device.KernelPaths, []string{"/dev/a", "/dev/z"}) ||
		!slices.Equal(device.ClientProtocols, []string{"pipewire", "pulse"}) ||
		!slices.Equal(device.Directions, []string{"capture", "playback"}) ||
		!slices.Equal(device.Profiles, []string{"a2dp", "hfp"}) ||
		!slices.Equal(device.UUIDs, []string{"a", "b"}) {
		t.Fatalf("normalized device = %#v", device)
	}
}
