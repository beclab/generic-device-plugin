package gamepadroutes

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-kit/log"
	"github.com/go-kit/log/level"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	podresourcesapi "k8s.io/kubelet/pkg/apis/podresources/v1"

	"github.com/squat/generic-device-plugin/platformdevices"
)

const (
	ResourceName              = "devices.bytetrade.io/gamepad-proxy"
	DefaultRuntimeDir         = "/run/olares-input-broker"
	DefaultPodResourcesSocket = "/var/lib/kubelet/pod-resources/kubelet.sock"
	inventoryAnnotation       = "bytetrade.io/devices"
)

var bluetoothSessionResource = schema.GroupVersionResource{Group: "app.bytetrade.io", Version: "v1alpha1", Resource: "bluetoothsessions"}

type Snapshot struct {
	SchemaVersion int          `json:"schemaVersion"`
	ValidUntil    time.Time    `json:"validUntil"`
	Routes        []Assignment `json:"routes,omitempty"`
}

type Assignment struct {
	SlotDeviceID string `json:"slotDeviceID"`
	PhysicalRef  string `json:"physicalRef"`
	PhysicalPath string `json:"physicalPath"`
}

type allocation struct{ DeviceID, PodUID string }
type sessionGamepad struct{ PodUID, Ref string }
type physicalGamepad struct {
	Ref   string
	Paths []string
}

type Publisher struct {
	NodeName           string
	Output             string
	RuntimeDir         string
	PodResourcesSocket string
	SlotCount          int
	Interval           time.Duration
	Lease              time.Duration
	Logger             log.Logger
	core               kubernetes.Interface
	dynamic            dynamic.Interface
	now                func() time.Time
}

func NewPublisher(nodeName, output, runtimeDir, podResourcesSocket string, slotCount int, logger log.Logger) (*Publisher, error) {
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	core, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	if runtimeDir == "" {
		runtimeDir = DefaultRuntimeDir
	}
	if output == "" {
		output = filepath.Join(runtimeDir, "routes.json")
	}
	if podResourcesSocket == "" {
		podResourcesSocket = DefaultPodResourcesSocket
	}
	if logger == nil {
		logger = log.NewNopLogger()
	}
	return &Publisher{NodeName: nodeName, Output: output, RuntimeDir: runtimeDir, PodResourcesSocket: podResourcesSocket, SlotCount: slotCount, Interval: 2 * time.Second, Lease: 10 * time.Second, Logger: logger, core: core, dynamic: dynamicClient, now: time.Now}, nil
}

func (p *Publisher) Run(ctx context.Context) error {
	if p.SlotCount <= 0 {
		return fmt.Errorf("input broker slot count must be positive")
	}
	ticker := time.NewTicker(p.Interval)
	defer ticker.Stop()
	for {
		if err := p.reconcile(ctx); err != nil && ctx.Err() == nil {
			_ = level.Warn(p.Logger).Log("msg", "publish input routes failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (p *Publisher) reconcile(ctx context.Context) error {
	allocations, err := p.allocations(ctx)
	if err != nil {
		return err
	}
	sessions, err := p.sessions(ctx)
	if err != nil {
		return err
	}
	devices, err := p.physicalGamepads(ctx)
	if err != nil {
		return err
	}
	snapshot := Snapshot{SchemaVersion: 1, ValidUntil: p.now().Add(p.Lease), Routes: selectAssignments(allocations, sessions, devices)}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.Output), 0755); err != nil {
		return err
	}
	temporary := p.Output + ".tmp"
	if err := os.WriteFile(temporary, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(temporary, p.Output)
}

func (p *Publisher) allocations(ctx context.Context) ([]allocation, error) {
	known := map[string]struct{}{}
	for index := 0; index < p.SlotCount; index++ {
		known[deviceID(filepath.Join(p.RuntimeDir, "devices", fmt.Sprintf("slot-%d", index)))] = struct{}{}
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, err := grpc.NewClient("passthrough:///kubelet-pod-resources", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p.PodResourcesSocket)
	}))
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	response, err := podresourcesapi.NewPodResourcesListerClient(connection).List(requestCtx, &podresourcesapi.ListPodResourcesRequest{})
	if err != nil {
		return nil, err
	}
	var result []allocation
	for _, podResources := range response.PodResources {
		pod, err := p.core.CoreV1().Pods(podResources.Namespace).Get(requestCtx, podResources.Name, metav1.GetOptions{})
		if err != nil || pod.Spec.NodeName != p.NodeName {
			continue
		}
		for _, container := range podResources.Containers {
			for _, devices := range container.Devices {
				if devices.ResourceName != ResourceName {
					continue
				}
				for _, id := range devices.DeviceIds {
					if _, ok := known[id]; ok {
						result = append(result, allocation{DeviceID: id, PodUID: string(pod.UID)})
					}
				}
			}
		}
	}
	return result, nil
}

func (p *Publisher) sessions(ctx context.Context) ([]sessionGamepad, error) {
	list, err := p.dynamic.Resource(bluetoothSessionResource).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var result []sessionGamepad
	for _, item := range list.Items {
		podUID, _, _ := unstructured.NestedString(item.Object, "spec", "podUID")
		capabilities, _, _ := unstructured.NestedSlice(item.Object, "status", "capabilities")
		for _, raw := range capabilities {
			capability, ok := raw.(map[string]any)
			if !ok || capability["type"] != "device.gamepad" || capability["state"] != "Ready" {
				continue
			}
			ref, _ := capability["ref"].(string)
			if podUID != "" && ref != "" {
				result = append(result, sessionGamepad{PodUID: podUID, Ref: ref})
			}
		}
	}
	return result, nil
}

func (p *Publisher) physicalGamepads(ctx context.Context) ([]physicalGamepad, error) {
	node, err := p.core.CoreV1().Nodes().Get(ctx, p.NodeName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var inventory platformdevices.Inventory
	if err := json.Unmarshal([]byte(node.Annotations[inventoryAnnotation]), &inventory); err != nil {
		return nil, err
	}
	var result []physicalGamepad
	for _, item := range inventory.Gamepad {
		if item.Transport != "bluetooth" || !item.Online || !item.Selectable {
			continue
		}
		var paths []string
		for _, path := range item.KernelPaths {
			if strings.HasPrefix(path, "/dev/input/event") {
				paths = append(paths, path)
			}
		}
		if len(paths) > 0 {
			sort.Strings(paths)
			result = append(result, physicalGamepad{Ref: item.ResourceName, Paths: paths})
		}
	}
	return result, nil
}

func selectAssignments(allocations []allocation, sessions []sessionGamepad, devices []physicalGamepad) []Assignment {
	refsByPod := map[string][]string{}
	for _, session := range sessions {
		refsByPod[session.PodUID] = append(refsByPod[session.PodUID], session.Ref)
	}
	deviceByRef := map[string]physicalGamepad{}
	for _, device := range devices {
		deviceByRef[device.Ref] = device
	}
	var result []Assignment
	for _, allocated := range allocations {
		refs := append([]string(nil), refsByPod[allocated.PodUID]...)
		sort.Strings(refs)
		for _, ref := range refs {
			device, ok := deviceByRef[ref]
			if !ok || len(device.Paths) == 0 {
				continue
			}
			result = append(result, Assignment{SlotDeviceID: allocated.DeviceID, PhysicalRef: ref, PhysicalPath: device.Paths[0]})
			break
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].SlotDeviceID < result[j].SlotDeviceID })
	return result
}

func deviceID(path string) string {
	h := sha1.New()
	h.Write([]byte("0"))
	h.Write([]byte(path))
	return fmt.Sprintf("%x", h.Sum(nil))
}
