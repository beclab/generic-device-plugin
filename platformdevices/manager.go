package platformdevices

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/go-kit/log"
	"github.com/go-kit/log/level"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/squat/generic-device-plugin/deviceplugin"
)

const scanInterval = 5 * time.Second

type ManagerConfig struct {
	NodeName                  string
	PluginDir                 string
	AudioEndpointSnapshotPath string
	Logger                    log.Logger
	Registerer                prometheus.Registerer
}

type runningPlugin struct {
	cancel      context.CancelFunc
	done        <-chan error
	metrics     *pluginMetrics
	kernelPaths []string
	count       uint
}

type pluginMetrics struct {
	registry   *prometheus.Registry
	registerer prometheus.Registerer
}

type Manager struct {
	config  ManagerConfig
	mu      sync.Mutex
	plugins map[string]runningPlugin
}

func NewManager(config ManagerConfig) *Manager {
	if config.Logger == nil {
		config.Logger = log.NewNopLogger()
	}
	if config.AudioEndpointSnapshotPath == "" {
		config.AudioEndpointSnapshotPath = DefaultAudioEndpointSnapshotPath
	}
	return &Manager{config: config, plugins: make(map[string]runningPlugin)}
}

func (m *Manager) Run(ctx context.Context) error {
	publisher, err := NewPublisher(m.config.NodeName)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
	defer m.stopAll()
	for {
		if err := m.reconcile(ctx, publisher); err != nil {
			_ = level.Error(m.config.Logger).Log("msg", "platform device reconciliation failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (m *Manager) reconcile(ctx context.Context, publisher *Publisher) error {
	devices, err := ScanWithOptions(ScanOptions{AudioEndpointSnapshotPath: m.config.AudioEndpointSnapshotPath})
	if err != nil {
		return err
	}
	managedDevices := append([]Device(nil), devices...)
	if proxy, available := gamepadProxyDeviceAt("/dev/uinput"); available {
		managedDevices = append(managedDevices, proxy)
	}
	current := make(map[string]Device, len(managedDevices))
	for _, device := range managedDevices {
		current[device.ResourceName] = device
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	stopped := make(map[string]struct{})
	for resourceName, running := range m.plugins {
		select {
		case runErr := <-running.done:
			running.metrics.unregister()
			delete(m.plugins, resourceName)
			if runErr != nil && ctx.Err() == nil {
				_ = level.Warn(m.config.Logger).Log("msg", "platform device plugin exited", "resource", resourceName, "err", runErr)
			}
			continue
		default:
		}
		device, exists := current[resourceName]
		if !exists || !pluginMatchesDevice(running, device) {
			running.cancel()
			running.metrics.unregister()
			delete(m.plugins, resourceName)
			stopped[resourceName] = struct{}{}
		}
	}
	for resourceName, device := range current {
		if !shouldRunDevicePlugin(device) {
			continue
		}
		if _, ok := m.plugins[resourceName]; ok {
			continue
		}
		if _, justStopped := stopped[resourceName]; justStopped {
			continue
		}
		count := device.PluginCount
		if count == 0 {
			count = 1
		}
		spec := &deviceplugin.DeviceSpec{Name: resourceName, Groups: []*deviceplugin.Group{{Count: count}}}
		for _, devicePath := range device.KernelPaths {
			spec.Groups[0].Paths = append(spec.Groups[0].Paths, &deviceplugin.Path{Path: devicePath, MountPath: devicePath, Permissions: "mrw", Type: deviceplugin.DevicePathType})
		}
		spec.Default()
		pluginCtx, cancel := context.WithCancel(ctx)
		metrics := newPluginMetrics(m.config.Registerer, resourceName)
		plugin := deviceplugin.NewGenericPlugin(spec, m.config.PluginDir, log.With(m.config.Logger, "resource", resourceName), metrics.registry, false)
		if err := metrics.register(); err != nil {
			cancel()
			return fmt.Errorf("register metrics for platform device %s: %w", resourceName, err)
		}
		done := make(chan error, 1)
		go func() { done <- plugin.Run(pluginCtx) }()
		m.plugins[resourceName] = runningPlugin{cancel: cancel, done: done, metrics: metrics, kernelPaths: append([]string(nil), device.KernelPaths...), count: count}
		_ = level.Info(m.config.Logger).Log("msg", "started platform device plugin", "resource", resourceName)
	}
	return publisher.Publish(ctx, BuildInventory(devices))
}

func shouldRunDevicePlugin(device Device) bool {
	return device.Selectable && device.PluginManaged
}

func pluginMatchesDevice(running runningPlugin, device Device) bool {
	count := device.PluginCount
	if count == 0 {
		count = 1
	}
	return shouldRunDevicePlugin(device) && running.count == count && slices.Equal(running.kernelPaths, device.KernelPaths)
}

func gamepadProxyDeviceAt(path string) (Device, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeDevice == 0 {
		return Device{}, false
	}
	return Device{
		ResourceName:  "devices.bytetrade.io/gamepad-proxy",
		KernelPaths:   []string{path},
		Selectable:    true,
		PluginManaged: true,
		PluginCount:   8,
		Type:          "gamepad-proxy",
	}, true
}

func newPluginMetrics(registerer prometheus.Registerer, resourceName string) *pluginMetrics {
	metrics := &pluginMetrics{registry: prometheus.NewRegistry()}
	if registerer != nil {
		metrics.registerer = prometheus.WrapRegistererWith(prometheus.Labels{"resource": resourceName}, registerer)
	}
	return metrics
}

func (m *pluginMetrics) register() error {
	if m.registerer == nil {
		return nil
	}
	return m.registerer.Register(m.registry)
}

func (m *pluginMetrics) unregister() {
	if m == nil || m.registerer == nil {
		return
	}
	m.registerer.Unregister(m.registry)
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, plugin := range m.plugins {
		plugin.cancel()
		select {
		case err := <-plugin.done:
			if err != nil {
				_ = level.Warn(m.config.Logger).Log("msg", fmt.Sprintf("plugin %s stopped with error", name), "err", err)
			}
		case <-time.After(time.Second):
		}
		plugin.metrics.unregister()
		delete(m.plugins, name)
	}
}
