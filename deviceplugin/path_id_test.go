package deviceplugin

import "testing"

func TestDeviceIDForPathsPreservesDiscoveryIdentity(t *testing.T) {
	first := DeviceIDForPaths(0, []string{"/dev/input/event20"})
	if first != DeviceIDForPaths(0, []string{"/dev/input/event20"}) {
		t.Fatal("device ID is not deterministic")
	}
	if first == DeviceIDForPaths(0, []string{"/dev/input/event21"}) {
		t.Fatal("different device paths produced the same ID")
	}
	if first == DeviceIDForPaths(1, []string{"/dev/input/event20"}) {
		t.Fatal("different group copies produced the same ID")
	}
}
