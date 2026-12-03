package gamepadproxy

import (
	"fmt"
	"sync"

	"github.com/squat/generic-device-plugin/deviceplugin"
)

const ResourceName = "devices.bytetrade.io/gamepad-proxy"

// Slot is one stable virtual controller exposed to at most one container.
// The uinput descriptor remains owned by the node broker; the container only
// receives EventPath through the Kubernetes Device Plugin allocation.
type Slot struct {
	Index     int
	EventPath string
	DeviceID  string

	mu    sync.Mutex
	write func([]byte) error
	close func() error
}

func (s *Slot) Write(event []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.write == nil {
		return fmt.Errorf("gamepad proxy slot %d is closed", s.Index)
	}
	return s.write(event)
}

func (s *Slot) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.close == nil {
		return nil
	}
	err := s.close()
	s.close = nil
	s.write = nil
	return err
}

type Pool struct {
	Slots []*Slot
}

func NewPool(count int) (*Pool, error) {
	if count <= 0 {
		return &Pool{}, nil
	}
	return newPool(count)
}

func (p *Pool) DeviceSpec() *deviceplugin.DeviceSpec {
	if p == nil || len(p.Slots) == 0 {
		return nil
	}
	spec := &deviceplugin.DeviceSpec{Name: ResourceName}
	for _, slot := range p.Slots {
		spec.Groups = append(spec.Groups, &deviceplugin.Group{Paths: []*deviceplugin.Path{{
			Path: slot.EventPath, MountPath: slot.EventPath, Permissions: "rw", Type: deviceplugin.DevicePathType,
		}}})
	}
	spec.Default()
	return spec
}

func (p *Pool) Close() error {
	if p == nil {
		return nil
	}
	var first error
	for _, slot := range p.Slots {
		if err := slot.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
