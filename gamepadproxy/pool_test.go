package gamepadproxy

import "testing"

func TestDeviceSpecRegistersStableSlotPool(t *testing.T) {
	pool := &Pool{Slots: []*Slot{
		{Index: 0, EventPath: "/dev/input/event20"},
		{Index: 1, EventPath: "/dev/input/event21"},
	}}
	spec := pool.DeviceSpec()
	if spec == nil || spec.Name != ResourceName || len(spec.Groups) != 2 {
		t.Fatalf("device spec = %#v", spec)
	}
	for i, group := range spec.Groups {
		if len(group.Paths) != 1 || group.Paths[0].Path != pool.Slots[i].EventPath || group.Paths[0].MountPath != pool.Slots[i].EventPath {
			t.Fatalf("slot %d path = %#v", i, group.Paths)
		}
	}
}
