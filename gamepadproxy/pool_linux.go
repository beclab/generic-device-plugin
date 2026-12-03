//go:build linux

package gamepadproxy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/squat/generic-device-plugin/deviceplugin"
	"golang.org/x/sys/unix"
)

const (
	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502
	uiDevSetup   = 0x405c5503
	uiAbsSetup   = 0x401c5504
	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiSetAbsBit  = 0x40045567

	evSyn = 0
	evKey = 1
	evAbs = 3

	busVirtual = 0x06

	btnSouth  = 0x130
	btnEast   = 0x131
	btnNorth  = 0x133
	btnWest   = 0x134
	btnTL     = 0x136
	btnTR     = 0x137
	btnTL2    = 0x138
	btnTR2    = 0x139
	btnSelect = 0x13a
	btnStart  = 0x13b
	btnMode   = 0x13c
	btnThumbL = 0x13d
	btnThumbR = 0x13e

	absX     = 0x00
	absY     = 0x01
	absZ     = 0x02
	absRX    = 0x03
	absRY    = 0x04
	absRZ    = 0x05
	absHat0X = 0x10
	absHat0Y = 0x11
)

type inputID struct {
	BusType uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type uinputSetup struct {
	ID           inputID
	Name         [80]byte
	FFEffectsMax uint32
}

type inputAbsInfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

type uinputAbsSetup struct {
	Code    uint16
	_       uint16
	AbsInfo inputAbsInfo
}

func newPool(count int) (*Pool, error) {
	pool := &Pool{}
	for i := 0; i < count; i++ {
		slot, err := createSlot(i)
		if err != nil {
			_ = pool.Close()
			return nil, err
		}
		pool.Slots = append(pool.Slots, slot)
	}
	return pool, nil
}

func createSlot(index int) (*Slot, error) {
	file, err := os.OpenFile("/dev/uinput", os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/uinput: %w", err)
	}
	fail := func(err error) (*Slot, error) {
		_ = file.Close()
		return nil, err
	}
	if err := ioctlInt(file.Fd(), uiSetEvBit, evSyn); err != nil {
		return fail(err)
	}
	if err := ioctlInt(file.Fd(), uiSetEvBit, evKey); err != nil {
		return fail(err)
	}
	for _, code := range []int{btnSouth, btnEast, btnNorth, btnWest, btnTL, btnTR, btnTL2, btnTR2, btnSelect, btnStart, btnMode, btnThumbL, btnThumbR} {
		if err := ioctlInt(file.Fd(), uiSetKeyBit, code); err != nil {
			return fail(err)
		}
	}
	if err := ioctlInt(file.Fd(), uiSetEvBit, evAbs); err != nil {
		return fail(err)
	}
	for _, code := range []uint16{absX, absY, absRX, absRY, absZ, absRZ, absHat0X, absHat0Y} {
		if err := ioctlInt(file.Fd(), uiSetAbsBit, int(code)); err != nil {
			return fail(err)
		}
		minimum, maximum := int32(-32768), int32(32767)
		if code == absZ || code == absRZ {
			minimum, maximum = 0, 255
		}
		if code == absHat0X || code == absHat0Y {
			minimum, maximum = -1, 1
		}
		setup := uinputAbsSetup{Code: code, AbsInfo: inputAbsInfo{Minimum: minimum, Maximum: maximum}}
		if err := ioctlPointer(file.Fd(), uiAbsSetup, unsafe.Pointer(&setup)); err != nil {
			return fail(fmt.Errorf("configure virtual gamepad axis %d: %w", code, err))
		}
	}
	name := fmt.Sprintf("Olares Virtual Gamepad Slot %d", index)
	setup := uinputSetup{ID: inputID{BusType: busVirtual, Vendor: 0x1d6b, Product: uint16(0x1000 + index), Version: 1}}
	copy(setup.Name[:], name)
	if err := ioctlPointer(file.Fd(), uiDevSetup, unsafe.Pointer(&setup)); err != nil {
		return fail(fmt.Errorf("configure virtual gamepad slot %d: %w", index, err))
	}
	before := inputEvents()
	if err := ioctlNoArg(file.Fd(), uiDevCreate); err != nil {
		return fail(fmt.Errorf("create virtual gamepad slot %d: %w", index, err))
	}
	eventPath, err := waitForEvent(name, before, 3*time.Second)
	if err != nil {
		_ = ioctlNoArg(file.Fd(), uiDevDestroy)
		return fail(err)
	}
	slot := &Slot{Index: index, EventPath: eventPath}
	slot.DeviceID = deviceplugin.DeviceIDForPaths(0, []string{eventPath})
	slot.write = func(event []byte) error {
		if len(event) == 0 {
			return nil
		}
		_, err := file.Write(event)
		return err
	}
	slot.close = func() error {
		destroyErr := ioctlNoArg(file.Fd(), uiDevDestroy)
		closeErr := file.Close()
		if destroyErr != nil {
			return destroyErr
		}
		return closeErr
	}
	return slot, nil
}

func inputEvents() map[string]struct{} {
	result := make(map[string]struct{})
	paths, _ := filepath.Glob("/sys/class/input/event*")
	for _, path := range paths {
		result[filepath.Base(path)] = struct{}{}
	}
	return result
}

func waitForEvent(name string, before map[string]struct{}, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		paths, _ := filepath.Glob("/sys/class/input/event*")
		for _, path := range paths {
			base := filepath.Base(path)
			if _, existed := before[base]; existed {
				continue
			}
			value, err := os.ReadFile(filepath.Join(path, "device", "name"))
			if err == nil && strings.TrimSpace(string(value)) == name {
				devicePath := filepath.Join("/dev/input", base)
				if waitForDevice(devicePath, deadline) == nil {
					return devicePath, nil
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	return "", fmt.Errorf("timed out waiting for virtual gamepad %q", name)
}

func waitForDevice(path string, deadline time.Time) error {
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return os.ErrNotExist
}

func ioctlInt(fd uintptr, request uintptr, value int) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, request, uintptr(value))
	if errno != 0 {
		return errno
	}
	return nil
}

func ioctlPointer(fd uintptr, request uintptr, value unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, request, uintptr(value))
	if errno != 0 {
		return errno
	}
	return nil
}

func ioctlNoArg(fd uintptr, request uintptr) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, request, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
