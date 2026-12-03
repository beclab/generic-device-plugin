package platformdevices

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

const DefaultAudioEndpointSnapshotPath = "/run/olares-audio-broker/endpoints.json"

type AudioEndpointSnapshot struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Endpoints     []BluetoothAudioEndpoint `json:"endpoints,omitempty"`
}

type BluetoothAudioEndpoint struct {
	ID              string   `json:"id"`
	Adapter         string   `json:"adapter"`
	Address         string   `json:"address"`
	DisplayName     string   `json:"displayName,omitempty"`
	Backend         string   `json:"backend"`
	SessionManager  string   `json:"sessionManager,omitempty"`
	ClientProtocols []string `json:"clientProtocols,omitempty"`
	Directions      []string `json:"directions,omitempty"`
	Profiles        []string `json:"profiles,omitempty"`
	Online          bool     `json:"online"`
	Selectable      bool     `json:"selectable"`
	Reason          string   `json:"reason,omitempty"`
}

func readAudioEndpointSnapshotAt(path string) ([]BluetoothAudioEndpoint, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var snapshot AudioEndpointSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if snapshot.SchemaVersion != 1 {
		return nil, fmt.Errorf("decode %s: unsupported schemaVersion %d", path, snapshot.SchemaVersion)
	}
	for i := range snapshot.Endpoints {
		snapshot.Endpoints[i].Address = normalizeBluetoothAddress(snapshot.Endpoints[i].Address)
		snapshot.Endpoints[i].Backend = strings.ToLower(strings.TrimSpace(snapshot.Endpoints[i].Backend))
		snapshot.Endpoints[i].SessionManager = strings.ToLower(strings.TrimSpace(snapshot.Endpoints[i].SessionManager))
		snapshot.Endpoints[i].ClientProtocols = sortedUnique(snapshot.Endpoints[i].ClientProtocols)
		snapshot.Endpoints[i].Directions = sortedUnique(snapshot.Endpoints[i].Directions)
		snapshot.Endpoints[i].Profiles = sortedUnique(snapshot.Endpoints[i].Profiles)
	}
	sort.Slice(snapshot.Endpoints, func(i, j int) bool {
		if snapshot.Endpoints[i].Adapter == snapshot.Endpoints[j].Adapter {
			if snapshot.Endpoints[i].Address == snapshot.Endpoints[j].Address {
				return snapshot.Endpoints[i].ID < snapshot.Endpoints[j].ID
			}
			return snapshot.Endpoints[i].Address < snapshot.Endpoints[j].Address
		}
		return snapshot.Endpoints[i].Adapter < snapshot.Endpoints[j].Adapter
	})
	return snapshot.Endpoints, nil
}

func buildBluetoothAudioCapabilities(endpoints []BluetoothAudioEndpoint, peripherals []Device) []Device {
	parents := make(map[string]Device, len(peripherals))
	for _, peripheral := range peripherals {
		parents[bluetoothEndpointKey(peripheral.Adapter, peripheral.Address)] = peripheral
	}
	result := make([]Device, 0, len(endpoints))
	for _, endpoint := range endpoints {
		parent, ok := parents[bluetoothEndpointKey(endpoint.Adapter, endpoint.Address)]
		if !ok {
			continue
		}
		endpointIdentity := endpoint.ID
		if endpointIdentity == "" {
			endpointIdentity = strings.Join(append(append([]string{}, endpoint.Directions...), endpoint.Profiles...), "\x00")
		}
		stable := !parent.IdentityUnstable
		uid := stableUID(strings.Join([]string{"uid=v1", "parent=" + parent.UID, "capability=audio", "endpoint=" + endpointIdentity}, "\x00"), stable)
		displayName := strings.TrimSpace(endpoint.DisplayName)
		if displayName == "" {
			displayName = strings.TrimSpace(parent.DisplayName + " Audio")
		}
		online := parent.Connected && parent.ServicesResolved && endpoint.Online
		selectable := online && endpoint.Selectable
		reason := endpoint.Reason
		if !supportedBluetoothAudioBackend(endpoint.Backend, endpoint.SessionManager) {
			selectable = false
			if reason == "" {
				reason = "unsupportedAudioBackend"
			}
		} else if !parent.Connected {
			selectable = false
			reason = "bluetoothDisconnected"
		} else if !parent.ServicesResolved {
			selectable = false
			reason = "servicesUnresolved"
		} else if !endpoint.Online && reason == "" {
			reason = "audioEndpointOffline"
		}
		result = append(result, Device{
			UID:              uid,
			ResourceName:     fmt.Sprintf("%s/audio-bt-%s", resourceDomain, uid),
			DisplayName:      displayName,
			Online:           online,
			Selectable:       selectable,
			PortUnstable:     !stable,
			IdentityUnstable: !stable,
			Reason:           reason,
			Adapter:          parent.Adapter,
			Address:          parent.Address,
			AccessMode:       "exclusive",
			Transport:        "bluetooth",
			Backend:          endpoint.Backend,
			SessionManager:   endpoint.SessionManager,
			ClientProtocols:  sortedUnique(endpoint.ClientProtocols),
			ParentRef:        parent.ResourceName,
			AdapterRef:       parent.AdapterRef,
			Directions:       sortedUnique(endpoint.Directions),
			Profiles:         sortedUnique(endpoint.Profiles),
			Connected:        parent.Connected,
			ServicesResolved: parent.ServicesResolved,
			Type:             "audio",
			PluginManaged:    false,
			physicalPath:     parent.physicalPath,
			serialBased:      stable,
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ResourceName < result[j].ResourceName })
	return result
}

func supportedBluetoothAudioBackend(backend, sessionManager string) bool {
	switch backend {
	case "pipewire":
		return sessionManager == "wireplumber"
	case "pulseaudio":
		return sessionManager == "pulseaudio"
	default:
		return false
	}
}

func bluetoothEndpointKey(adapter, address string) string {
	return adapter + "\x00" + normalizeBluetoothAddress(address)
}
