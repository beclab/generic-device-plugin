package platformdevices

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"k8s.io/klog/v2"
)

const (
	blueZAdapterInterface = "org.bluez.Adapter1"
	blueZDeviceInterface  = "org.bluez.Device1"
)

type bluetoothAdapterMetadata struct {
	Name    string
	Address string
}

type bluetoothPeripheralMetadata struct {
	Adapter          string
	Name             string
	Address          string
	AddressType      string
	Paired           bool
	Connected        bool
	Trusted          bool
	ServicesResolved bool
	UUIDs            []string
}

type bluetoothSnapshot struct {
	adapters    map[string]bluetoothAdapterMetadata
	peripherals []bluetoothPeripheralMetadata
}

func readBlueZSnapshot() bluetoothSnapshot {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		klog.V(4).Infof("connect to BlueZ system bus: %v", err)
		return bluetoothSnapshot{}
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	call := conn.Object("org.bluez", "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0)
	if call.Err != nil {
		klog.V(4).Infof("read BlueZ managed objects: %v", call.Err)
		return bluetoothSnapshot{}
	}
	if err := call.Store(&objects); err != nil {
		klog.V(4).Infof("decode BlueZ managed objects: %v", err)
		return bluetoothSnapshot{}
	}
	return parseBlueZManagedObjects(objects)
}

func parseBlueZManagedObjects(objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant) bluetoothSnapshot {
	result := bluetoothSnapshot{adapters: make(map[string]bluetoothAdapterMetadata)}
	for objectPath, interfaces := range objects {
		if properties, ok := interfaces[blueZAdapterInterface]; ok {
			adapter := filepath.Base(string(objectPath))
			name := dbusString(properties["Name"])
			if name == "" {
				name = dbusString(properties["Alias"])
			}
			result.adapters[adapter] = bluetoothAdapterMetadata{Name: name, Address: normalizeBluetoothAddress(dbusString(properties["Address"]))}
		}
		properties, ok := interfaces[blueZDeviceInterface]
		if !ok {
			continue
		}
		adapterPath := dbusObjectPath(properties["Adapter"])
		name := dbusString(properties["Name"])
		if name == "" {
			name = dbusString(properties["Alias"])
		}
		result.peripherals = append(result.peripherals, bluetoothPeripheralMetadata{
			Adapter:          filepath.Base(string(adapterPath)),
			Name:             name,
			Address:          normalizeBluetoothAddress(dbusString(properties["Address"])),
			AddressType:      strings.ToLower(dbusString(properties["AddressType"])),
			Paired:           dbusBool(properties["Paired"]),
			Connected:        dbusBool(properties["Connected"]),
			Trusted:          dbusBool(properties["Trusted"]),
			ServicesResolved: dbusBool(properties["ServicesResolved"]),
			UUIDs:            sortedUnique(dbusStrings(properties["UUIDs"])),
		})
	}
	sort.Slice(result.peripherals, func(i, j int) bool {
		if result.peripherals[i].Adapter == result.peripherals[j].Adapter {
			return result.peripherals[i].Address < result.peripherals[j].Address
		}
		return result.peripherals[i].Adapter < result.peripherals[j].Adapter
	})
	return result
}

func buildBluetoothPeripherals(metadata []bluetoothPeripheralMetadata, adapters []Device) []Device {
	adapterByName := make(map[string]Device, len(adapters))
	for _, adapter := range adapters {
		adapterByName[adapter.Adapter] = adapter
	}
	result := make([]Device, 0, len(metadata))
	for _, peripheral := range metadata {
		adapter, ok := adapterByName[peripheral.Adapter]
		if !ok || peripheral.Address == "" {
			continue
		}
		stable := peripheral.AddressType == "public" || peripheral.Paired
		identity := strings.Join([]string{"uid=v1", "adapter=" + adapter.UID, "address=" + peripheral.Address}, "\x00")
		uid := stableUID(identity, stable)
		displayName := peripheral.Name
		if displayName == "" {
			displayName = peripheral.Address
		}
		result = append(result, Device{
			UID:              uid,
			ResourceName:     fmt.Sprintf("%s/bluetooth-device-%s", resourceDomain, uid),
			DisplayName:      displayName,
			Online:           true,
			Selectable:       false,
			PortUnstable:     !stable,
			IdentityUnstable: !stable,
			Adapter:          peripheral.Adapter,
			Address:          peripheral.Address,
			AdapterRef:       adapter.ResourceName,
			Paired:           peripheral.Paired,
			Connected:        peripheral.Connected,
			Trusted:          peripheral.Trusted,
			ServicesResolved: peripheral.ServicesResolved,
			UUIDs:            sortedUnique(peripheral.UUIDs),
			Type:             "bluetooth-device",
			PluginManaged:    false,
			physicalPath:     adapter.physicalPath,
			serialBased:      stable,
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ResourceName < result[j].ResourceName })
	return result
}

func dbusString(value dbus.Variant) string {
	result, _ := value.Value().(string)
	return strings.TrimSpace(result)
}

func dbusBool(value dbus.Variant) bool {
	result, _ := value.Value().(bool)
	return result
}

func dbusStrings(value dbus.Variant) []string {
	result, _ := value.Value().([]string)
	return result
}

func dbusObjectPath(value dbus.Variant) dbus.ObjectPath {
	result, _ := value.Value().(dbus.ObjectPath)
	return result
}

func normalizeBluetoothAddress(address string) string {
	return strings.ToUpper(strings.TrimSpace(address))
}
