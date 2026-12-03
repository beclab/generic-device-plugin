package platformdevices

import (
	"testing"

	"github.com/go-kit/log"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/squat/generic-device-plugin/deviceplugin"
)

func TestPluginMetricsCanRegisterAgainAfterUnregister(t *testing.T) {
	root := prometheus.NewRegistry()
	const resourceName = "devices.bytetrade.io/serial-s-test"
	spec := &deviceplugin.DeviceSpec{
		Name:   resourceName,
		Groups: []*deviceplugin.Group{{Count: 1}},
	}
	spec.Default()

	first := newPluginMetrics(root, resourceName)
	deviceplugin.NewGenericPlugin(spec, t.TempDir(), log.NewNopLogger(), first.registry, false)
	if err := first.register(); err != nil {
		t.Fatalf("register first plugin metrics: %v", err)
	}
	first.unregister()

	second := newPluginMetrics(root, resourceName)
	deviceplugin.NewGenericPlugin(spec, t.TempDir(), log.NewNopLogger(), second.registry, false)
	if err := second.register(); err != nil {
		t.Fatalf("register replacement plugin metrics: %v", err)
	}
}

func TestPluginMetricsUseResourceLabel(t *testing.T) {
	root := prometheus.NewRegistry()
	const resourceName = "devices.bytetrade.io/audio-p-test"
	metrics := newPluginMetrics(root, resourceName)
	metrics.registry.MustRegister(prometheus.NewGauge(prometheus.GaugeOpts{Name: "platform_device_test_metric"}))
	if err := metrics.register(); err != nil {
		t.Fatal(err)
	}

	families, err := root.Gather()
	if err != nil {
		t.Fatal(err)
	}
	if len(families) != 1 || len(families[0].Metric) != 1 {
		t.Fatalf("unexpected gathered metrics: %#v", families)
	}
	labels := families[0].Metric[0].Label
	if len(labels) != 1 || labels[0].GetName() != "resource" || labels[0].GetValue() != resourceName {
		t.Fatalf("resource label = %#v", labels)
	}
}

func TestShouldRunDevicePlugin(t *testing.T) {
	tests := []struct {
		name   string
		device Device
		want   bool
	}{
		{name: "managed selectable device", device: Device{Selectable: true, PluginManaged: true}, want: true},
		{name: "unselectable device", device: Device{Selectable: false, PluginManaged: true}, want: false},
		{name: "Bluetooth inventory only", device: Device{Type: "bluetooth", Selectable: true, PluginManaged: false}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldRunDevicePlugin(tt.device); got != tt.want {
				t.Fatalf("shouldRunDevicePlugin() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestPluginMatchesDeviceRestartsWhenPathsChange(t *testing.T) {
	running := runningPlugin{kernelPaths: []string{"/dev/input/event12", "/dev/hidraw3"}}
	if !pluginMatchesDevice(running, Device{Selectable: true, PluginManaged: true, KernelPaths: []string{"/dev/input/event12", "/dev/hidraw3"}}) {
		t.Fatal("unchanged paths should keep the plugin running")
	}
	if pluginMatchesDevice(running, Device{Selectable: true, PluginManaged: true, KernelPaths: []string{"/dev/input/event15", "/dev/hidraw5"}}) {
		t.Fatal("changed paths should restart the plugin")
	}
	if pluginMatchesDevice(running, Device{Selectable: true, PluginManaged: false, KernelPaths: running.kernelPaths}) {
		t.Fatal("an inventory-only device should stop the plugin")
	}
}
