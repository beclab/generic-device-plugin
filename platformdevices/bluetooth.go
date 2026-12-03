package platformdevices

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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

// blueZFailureGrace covers a bluetoothd restart. Within it a failed read
// reuses the previous snapshot unchanged; dropping the peripherals would
// revoke every Bluetooth session and grant only to restore them seconds later.
const blueZFailureGrace = 30 * time.Second

func readBlueZSnapshot() (bluetoothSnapshot, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return bluetoothSnapshot{}, fmt.Errorf("connect to BlueZ system bus: %w", err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	call := conn.Object("org.bluez", "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0)
	if call.Err != nil {
		return bluetoothSnapshot{}, fmt.Errorf("read BlueZ managed objects: %w", call.Err)
	}
	if err := call.Store(&objects); err != nil {
		return bluetoothSnapshot{}, fmt.Errorf("decode BlueZ managed objects: %w", err)
	}
	return parseBlueZManagedObjects(objects), nil
}

// blueZSnapshotCache remembers the last successful BlueZ read.
type blueZSnapshotCache struct {
	mu     sync.Mutex
	last   bluetoothSnapshot
	readAt time.Time
}

var blueZSnapshots blueZSnapshotCache

// resolve returns the snapshot a scan should use. After the grace period
// the previous peripherals stay listed, keeping their resources, but are
// reported disconnected because BlueZ can no longer vouch for them.
func (c *blueZSnapshotCache) resolve(snapshot bluetoothSnapshot, err error, now time.Time) bluetoothSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.last, c.readAt = snapshot, now
		return snapshot
	}
	if c.readAt.IsZero() {
		klog.V(4).Infof("%v", err)
		return bluetoothSnapshot{}
	}
	if now.Sub(c.readAt) <= blueZFailureGrace {
		klog.V(2).Infof("%v; reusing BlueZ snapshot from %s", err, c.readAt.Format(time.RFC3339))
		return c.last
	}
	klog.V(2).Infof("%v; BlueZ unavailable since %s, reporting peripherals disconnected", err, c.readAt.Format(time.RFC3339))
	degraded := bluetoothSnapshot{adapters: c.last.adapters, peripherals: make([]bluetoothPeripheralMetadata, len(c.last.peripherals))}
	for i, peripheral := range c.last.peripherals {
		peripheral.Connected = false
		peripheral.ServicesResolved = false
		degraded.peripherals[i] = peripheral
	}
	return degraded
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
		if !ok || !validBluetoothAddress(peripheral.Address) || (!peripheral.Paired && !peripheral.Connected) {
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
			Online:           peripheral.Connected,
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

func validBluetoothAddress(address string) bool {
	hardwareAddress, err := net.ParseMAC(strings.TrimSpace(address))
	if err != nil || len(hardwareAddress) != 6 {
		return false
	}
	allZero, allBroadcast := true, true
	for _, value := range hardwareAddress {
		allZero = allZero && value == 0
		allBroadcast = allBroadcast && value == 0xff
	}
	return !allZero && !allBroadcast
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
