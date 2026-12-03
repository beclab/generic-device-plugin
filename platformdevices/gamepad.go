package platformdevices

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var bluetoothAddressPattern = regexp.MustCompile(`(?i)^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)

type gamepadPathGroup struct {
	parent string
	paths  []string
}

func scanGamepads() ([]Device, map[string]struct{}, error) {
	events, err := filepath.Glob("/dev/input/event*")
	if err != nil {
		return nil, nil, err
	}
	joysticks, err := filepath.Glob("/dev/input/js*")
	if err != nil {
		return nil, nil, err
	}
	hidraw, err := filepath.Glob("/dev/hidraw*")
	if err != nil {
		return nil, nil, err
	}
	groups := groupGamepadPaths(events, joysticks, hidraw, isGamepadEvent, gamepadParentForDevicePath)
	devices := make([]Device, 0, len(groups))
	paths := make(map[string]struct{})
	for _, group := range groups {
		devices = append(devices, inspectGamepadDevice(group.paths, group.parent))
		for _, path := range group.paths {
			paths[path] = struct{}{}
		}
	}
	return devices, paths, nil
}

func groupGamepadPaths(events, joysticks, hidraw []string, isGamepad func(string) bool, parentFor func(string) (string, bool)) []gamepadPathGroup {
	gamepadParents := make(map[string]struct{})
	for _, path := range events {
		if !isGamepad(path) {
			continue
		}
		if parent, ok := parentFor(path); ok {
			gamepadParents[parent] = struct{}{}
		}
	}
	byParent := make(map[string]map[string]struct{}, len(gamepadParents))
	for _, paths := range [][]string{events, joysticks, hidraw} {
		for _, path := range paths {
			parent, ok := parentFor(path)
			if !ok {
				continue
			}
			if _, gamepad := gamepadParents[parent]; !gamepad {
				continue
			}
			if byParent[parent] == nil {
				byParent[parent] = make(map[string]struct{})
			}
			byParent[parent][path] = struct{}{}
		}
	}
	result := make([]gamepadPathGroup, 0, len(byParent))
	for parent, pathSet := range byParent {
		paths := make([]string, 0, len(pathSet))
		for path := range pathSet {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		result = append(result, gamepadPathGroup{parent: parent, paths: paths})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].parent < result[j].parent })
	return result
}

func gamepadParentForDevicePath(devicePath string) (string, bool) {
	class := "input"
	if strings.HasPrefix(filepath.Base(devicePath), "hidraw") {
		class = "hidraw"
	}
	sysPath, err := sysfsDevicePath(devicePath, class, filepath.Base(devicePath))
	if err != nil {
		return "", false
	}
	if hidParent, ok := ancestorWithSubsystem(sysPath, "hid"); ok {
		return hidParent, true
	}
	if usbParent, ok := usbParentFromSysPath(sysPath); ok {
		return usbParent, true
	}
	if class == "input" {
		return sysPath, true
	}
	return "", false
}

func ancestorWithSubsystem(sysPath, subsystem string) (string, bool) {
	for current := sysPath; current != "/" && strings.HasPrefix(current, "/sys/"); current = filepath.Dir(current) {
		target, err := filepath.EvalSymlinks(filepath.Join(current, "subsystem"))
		if err == nil && filepath.Base(target) == subsystem {
			return current, true
		}
	}
	return "", false
}

func usbParentFromSysPath(sysPath string) (string, bool) {
	for current := sysPath; current != "/" && strings.HasPrefix(current, "/sys/"); current = filepath.Dir(current) {
		if readTrimmed(filepath.Join(current, "idVendor")) != "" && readTrimmed(filepath.Join(current, "idProduct")) != "" {
			return current, true
		}
	}
	return "", false
}

func inspectGamepadDevice(paths []string, parent string) Device {
	paths = sortedUnique(paths)
	primary := paths[0]
	for _, path := range paths {
		if strings.HasPrefix(path, "/dev/input/event") {
			primary = path
			break
		}
	}
	properties := readUdevProperties(primary)
	hidProperties := readKeyValueFile(filepath.Join(parent, "uevent"))
	displayName := strings.TrimSpace(hidProperties["HID_NAME"])
	if displayName == "" {
		displayName = readTrimmed(filepath.Join(parent, "name"))
	}
	if displayName == "" {
		displayName = udevDisplayName(properties)
	}
	if displayName == "" {
		displayName = filepath.Base(primary)
	}

	physicalPath := properties["ID_PATH"]
	if physicalPath == "" {
		physicalPath = parent
	}
	uniq := readTrimmed(filepath.Join(parent, "uniq"))
	if uniq == "" {
		uniq = strings.TrimSpace(hidProperties["HID_UNIQ"])
	}
	identity := ""
	stable := false
	transport := "hid"
	usbParent, hasUSBParent := usbParentFromSysPath(parent)
	if hasUSBParent {
		transport = "usb"
	}
	if uniq != "" {
		identity = strings.Join([]string{"uid=v2", "bus=hid", "id=" + hidProperties["HID_ID"], "uniq=" + uniq, "class=gamepad"}, "\x00")
		stable = true
	} else if hasUSBParent {
		identity, stable = buildUSBIdentity(usbParent, usbPhysicalPath(properties, usbParent), "class=gamepad")
	} else {
		identity = strings.Join([]string{"uid=v2", "bus=input", "path=" + physicalPath, "class=gamepad"}, "\x00")
	}
	uid := stableUID(identity, stable)
	device := Device{
		UID:           uid,
		ResourceName:  fmt.Sprintf("%s/gamepad-%s", resourceDomain, uid),
		DisplayName:   displayName,
		Online:        true,
		Selectable:    true,
		KernelPaths:   paths,
		PortUnstable:  !stable,
		Transport:     transport,
		AccessMode:    "exclusive",
		Type:          "gamepad",
		PluginManaged: true,
		physicalPath:  physicalPath,
		serialBased:   stable,
	}
	if bluetoothAddressPattern.MatchString(uniq) {
		device.Address = normalizeBluetoothAddress(uniq)
		device.Transport = "bluetooth"
		device.Selectable = false
		device.Reason = "bluetoothParentUnavailable"
		device.PluginManaged = false
	}
	return device
}

func associateBluetoothGamepads(gamepads, peripherals []Device) []Device {
	parents := make(map[string]Device, len(peripherals))
	for _, peripheral := range peripherals {
		parents[normalizeBluetoothAddress(peripheral.Address)] = peripheral
	}
	result := make([]Device, 0, len(gamepads))
	for _, gamepad := range gamepads {
		if gamepad.Transport != "bluetooth" {
			result = append(result, gamepad)
			continue
		}
		parent, ok := parents[normalizeBluetoothAddress(gamepad.Address)]
		if !ok {
			result = append(result, gamepad)
			continue
		}
		stable := !parent.IdentityUnstable
		uid := stableUID(strings.Join([]string{"uid=v1", "parent=" + parent.UID, "capability=gamepad"}, "\x00"), stable)
		gamepad.UID = uid
		gamepad.ResourceName = fmt.Sprintf("%s/gamepad-bt-%s", resourceDomain, uid)
		gamepad.ParentRef = parent.ResourceName
		gamepad.AdapterRef = parent.AdapterRef
		gamepad.Adapter = parent.Adapter
		gamepad.Online = parent.Connected
		gamepad.Selectable = parent.Connected
		gamepad.PortUnstable = !stable
		gamepad.IdentityUnstable = !stable
		gamepad.Profiles = []string{"hid"}
		gamepad.PluginManaged = false
		gamepad.Reason = ""
		if !parent.Connected {
			gamepad.Reason = "bluetoothDisconnected"
		}
		result = append(result, gamepad)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ResourceName < result[j].ResourceName })
	return result
}

func readKeyValueFile(name string) map[string]string {
	result := make(map[string]string)
	data, err := os.ReadFile(name)
	if err != nil {
		return result
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			result[key] = value
		}
	}
	return result
}

func isGamepadEvent(devicePath string) bool {
	name := readTrimmed(filepath.Join("/sys/class/input", filepath.Base(devicePath), "device", "name"))
	if isOlaresVirtualGamepad(name) {
		return false
	}
	return readUdevProperties(devicePath)["ID_INPUT_JOYSTICK"] == "1"
}

func isOlaresVirtualGamepad(name string) bool {
	return strings.HasPrefix(name, "Olares Virtual Gamepad Slot ")
}
