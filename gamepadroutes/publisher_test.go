package gamepadroutes

import "testing"

func TestDeviceIDMatchesGenericPathPlugin(t *testing.T) {
	if got, want := deviceID("/run/olares-input-broker/devices/slot-0"), "5fe14e9a01f3f942eaadcbf6db97ab683b3a404b"; got != want {
		t.Fatalf("device ID=%s, want %s", got, want)
	}
}

func TestSelectAssignmentsRequiresAllocationSessionAndDevice(t *testing.T) {
	result := selectAssignments(
		[]allocation{{DeviceID: "slot-0", PodUID: "pod-a"}, {DeviceID: "slot-1", PodUID: "pod-b"}},
		[]sessionGamepad{{PodUID: "pod-a", Ref: "pad-z"}, {PodUID: "pod-a", Ref: "pad-a"}, {PodUID: "pod-b", Ref: "missing"}},
		[]physicalGamepad{{Ref: "pad-z", Paths: []string{"/dev/input/event12"}}, {Ref: "pad-a", Paths: []string{"/dev/input/event11"}}},
	)
	if len(result) != 1 || result[0].SlotDeviceID != "slot-0" || result[0].PhysicalRef != "pad-a" || result[0].PhysicalPath != "/dev/input/event11" {
		t.Fatalf("assignments=%#v", result)
	}
}
