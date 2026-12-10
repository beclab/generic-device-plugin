package platformdevices

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

const DefaultAudioEndpointSnapshotPath = "/run/olares-audio-broker/endpoints.json"

// The broker rewrites the snapshot after every successful discovery, every 5s
// by default. An older snapshot means the broker is down or cannot discover
// endpoints, so its endpoints are reported offline instead of available.
const audioEndpointSnapshotMaxAge = 30 * time.Second

type AudioEndpointSnapshot struct {
	SchemaVersion int                      `json:"schemaVersion"`
	GeneratedAt   time.Time                `json:"generatedAt,omitempty"`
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

// readAudioEndpointSnapshotAt returns the endpoints and when they were
// generated. Snapshots without generatedAt fall back to the file mtime.
func readAudioEndpointSnapshotAt(path string) ([]BluetoothAudioEndpoint, time.Time, error) {
	if path == "" {
		return nil, time.Time{}, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read %s: %w", path, err)
	}
	var snapshot AudioEndpointSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, time.Time{}, fmt.Errorf("decode %s: %w", path, err)
	}
	if snapshot.SchemaVersion != 1 {
		return nil, time.Time{}, fmt.Errorf("decode %s: unsupported schemaVersion %d", path, snapshot.SchemaVersion)
	}
	generatedAt := snapshot.GeneratedAt
	if generatedAt.IsZero() {
		info, err := os.Stat(path)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("stat %s: %w", path, err)
		}
		generatedAt = info.ModTime()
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
	return snapshot.Endpoints, generatedAt, nil
}

// markAudioEndpointsStale keeps endpoints listed, so attachments keep their
// resource, but stops advertising them as usable.
func markAudioEndpointsStale(endpoints []BluetoothAudioEndpoint) {
	for i := range endpoints {
		endpoints[i].Online = false
		endpoints[i].Selectable = false
		endpoints[i].Reason = "audioEndpointSnapshotStale"
	}
}

// buildBluetoothAudioCapabilities publishes one audio capability per
// peripheral. Its identity is derived from the peripheral only: the endpoint
// ID names the audio backend (pulse:, pipewire:) and its profiles change with
// A2DP/HFP switches, neither of which may change the resource that
// attachments and grants refer to.
func buildBluetoothAudioCapabilities(endpoints []BluetoothAudioEndpoint, peripherals []Device) []Device {
	parents := make(map[string]Device, len(peripherals))
	for _, peripheral := range peripherals {
		parents[bluetoothEndpointKey(peripheral.Adapter, peripheral.Address)] = peripheral
	}
	selected := make(map[string]BluetoothAudioEndpoint, len(endpoints))
	for _, endpoint := range endpoints {
		key := bluetoothEndpointKey(endpoint.Adapter, endpoint.Address)
		if _, ok := parents[key]; !ok {
			continue
		}
		if current, exists := selected[key]; !exists || preferAudioEndpoint(endpoint, current) {
			selected[key] = endpoint
		}
	}
	result := make([]Device, 0, len(selected))
	for key, endpoint := range selected {
		parent := parents[key]
		stable := !parent.IdentityUnstable
		uid := stableUID(strings.Join([]string{"uid=v2", "parent=" + parent.UID, "capability=audio"}, "\x00"), stable)
		displayName := strings.TrimSpace(endpoint.DisplayName)
		if displayName == "" {
			displayName = strings.TrimSpace(parent.DisplayName + " Audio")
		}
		// ServicesResolved describes BlueZ's complete service discovery, not
		// whether the audio transport is usable. Some headsets keep it false
		// while PulseAudio/PipeWire already exposes working sources and sinks.
		// A live broker endpoint is the capability-specific readiness signal.
		online := parent.Connected && endpoint.Online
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

// preferAudioEndpoint orders duplicate endpoints of one peripheral. The broker
// already selects one per device; this keeps the result deterministic if a
// snapshot carries several.
func preferAudioEndpoint(candidate, current BluetoothAudioEndpoint) bool {
	rank := func(endpoint BluetoothAudioEndpoint) int {
		score := 0
		if supportedBluetoothAudioBackend(endpoint.Backend, endpoint.SessionManager) {
			score += 4
		}
		if endpoint.Selectable {
			score += 2
		}
		if endpoint.Online {
			score++
		}
		return score
	}
	if rank(candidate) != rank(current) {
		return rank(candidate) > rank(current)
	}
	return candidate.ID < current.ID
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
