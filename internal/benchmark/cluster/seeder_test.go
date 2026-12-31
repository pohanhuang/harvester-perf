package cluster

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

const ns = "tink-system"

func newDyn(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{ClusterGVR: "ClusterList", AddonGVR: "AddonList"}, objs...)
}

func seederCluster(name, inventory string, status map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metal.harvesterhci.io/v1alpha1", "kind": "Cluster",
		"metadata": map[string]any{"name": name, "namespace": ns},
		"spec": map[string]any{"nodes": []any{map[string]any{
			"inventoryReference": map[string]any{"name": inventory, "namespace": ns},
		}}},
	}}
	if status != nil {
		u.Object["status"] = status
	}
	return u
}

func testSeeder(dyn dynamic.Interface, log *bytes.Buffer) *Seeder {
	return &Seeder{
		Dyn: dyn, Namespace: ns, Name: "hvperf-1", RunID: "1", Version: "v1.9.0",
		Inventory: "hp-43", AddressPool: "pool", VLANID: 2021, Log: log,
		Poll: 5 * time.Millisecond, InstallTimeout: time.Second, HarvesterTimeout: time.Second,
		MonitoringTimeout: time.Second, MonitoringWarmup: time.Millisecond,
	}
}

func isoServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/iso/v1.9.0/harvester-v1.9.0-amd64.iso":
		case "/iso/":
			_, _ = w.Write([]byte(`<a href="v1.9.0/">v1.9.0/</a> <a href="v1.8.2/">x</a> <a href="?C=N">sort</a> <a href="v1.9.0/">again</a>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPreflight(t *testing.T) {
	srv := isoServer(t)
	ctx := context.Background()

	t.Run("ok, trailing slash trimmed", func(t *testing.T) {
		s := testSeeder(newDyn(seederCluster("other", "hp-44", nil)), &bytes.Buffer{})
		s.ImageURL = srv.URL + "/iso/"
		if err := s.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		if s.ImageURL != srv.URL+"/iso" {
			t.Fatalf("ImageURL %q", s.ImageURL)
		}
	})
	t.Run("iso missing lists dirs", func(t *testing.T) {
		s := testSeeder(newDyn(), &bytes.Buffer{})
		s.ImageURL, s.Version = srv.URL+"/iso", "v1.9.9"
		err := s.Preflight(ctx)
		if err == nil || !strings.Contains(err.Error(), "ISO not found") || !strings.Contains(err.Error(), "available: v1.8.2 v1.9.0") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("inventory in use", func(t *testing.T) {
		s := testSeeder(newDyn(seederCluster("hvperf-0", "hp-43", nil)), &bytes.Buffer{})
		s.ImageURL = srv.URL + "/iso"
		if err := s.Preflight(ctx); err == nil || !strings.Contains(err.Error(), "used by Cluster(s) in tink-system: hvperf-0") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestCreate(t *testing.T) {
	dyn := newDyn()
	s := testSeeder(dyn, &bytes.Buffer{})
	s.ImageURL = "http://h/iso"
	if err := s.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	c, err := dyn.Resource(ClusterGVR).Namespace(ns).Get(context.Background(), "hvperf-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	str := func(f ...string) string { v, _, _ := unstructured.NestedString(c.Object, f...); return v }
	vlan, _, _ := unstructured.NestedInt64(c.Object, "spec", "clusterConfig", "vlanID")
	wipe, _, _ := unstructured.NestedBool(c.Object, "spec", "clusterConfig", "wipeDisks")
	nodes, _, _ := unstructured.NestedSlice(c.Object, "spec", "nodes")
	inv, _, _ := unstructured.NestedString(asMap(nodes[0]), "inventoryReference", "name")
	pool, _, _ := unstructured.NestedString(asMap(nodes[0]), "addressPoolReference", "name")
	if str("spec", "version") != "v1.9.0" || str("spec", "imageURL") != "http://h/iso" || vlan != 2021 || !wipe ||
		len(nodes) != 1 || inv != "hp-43" || pool != "pool" || str("spec", "vipConfig", "addressPoolReference", "name") != "pool" ||
		c.GetLabels()[runIDLabel] != "1" {
		t.Fatalf("cluster %v", c.Object)
	}
}

func harvesterDeploy(ready bool) *appsv1.Deployment {
	one := int32(1)
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "harvester", Namespace: "harvester-system", Generation: 1},
		Spec: appsv1.DeploymentSpec{Replicas: &one}}
	if ready {
		d.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
	}
	return d
}

func TestWait(t *testing.T) {
	ctx := context.Background()
	running := map[string]any{"status": "clusterRunning", "clusterAddress": "192.0.2.5", "token": "tok"}

	t.Run("installs then harvester rolls out", func(t *testing.T) {
		dyn := newDyn(seederCluster("hvperf-1", "hp-43", map[string]any{"status": "tinkWorkflowCreated"}))
		log := &bytes.Buffer{}
		s := testSeeder(dyn, log)
		var kcCalls atomic.Int32
		s.kubeconfig = func(_ context.Context, addr, token string) ([]byte, error) {
			if addr != "192.0.2.5" || token != "tok" {
				t.Errorf("kubeconfig(%s, %s)", addr, token)
			}
			if kcCalls.Add(1) == 1 {
				return nil, errors.New("bootstrap not up") // retried
			}
			return []byte("KC"), nil
		}
		s.targets = func([]byte) (kubernetes.Interface, dynamic.Interface, error) {
			return k8sfake.NewClientset(harvesterDeploy(true)), nil, nil
		}
		go func() {
			time.Sleep(30 * time.Millisecond)
			_, _ = dyn.Resource(ClusterGVR).Namespace(ns).Update(ctx, seederCluster("hvperf-1", "hp-43", running), metav1.UpdateOptions{})
		}()
		kc, err := s.Wait(ctx)
		if err != nil || string(kc) != "KC" {
			t.Fatalf("kc %q err %v", kc, err)
		}
		if !strings.Contains(log.String(), "Cluster hvperf-1: tinkWorkflowCreated") || !strings.Contains(log.String(), "Cluster hvperf-1: clusterRunning") {
			t.Fatalf("log %s", log)
		}
	})
	t.Run("install timeout", func(t *testing.T) {
		s := testSeeder(newDyn(seederCluster("hvperf-1", "hp-43", map[string]any{"status": "tinkWorkflowCreated"})), &bytes.Buffer{})
		s.InstallTimeout = 50 * time.Millisecond
		if _, err := s.Wait(ctx); err == nil || !strings.Contains(err.Error(), "last status: tinkWorkflowCreated") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("harvester timeout", func(t *testing.T) {
		s := testSeeder(newDyn(seederCluster("hvperf-1", "hp-43", running)), &bytes.Buffer{})
		s.HarvesterTimeout = 50 * time.Millisecond
		s.kubeconfig = func(context.Context, string, string) ([]byte, error) { return []byte("KC"), nil }
		s.targets = func([]byte) (kubernetes.Interface, dynamic.Interface, error) {
			return k8sfake.NewClientset(harvesterDeploy(false)), nil, nil
		}
		if _, err := s.Wait(ctx); err == nil || !strings.Contains(err.Error(), "deploy/harvester") {
			t.Fatalf("got %v", err)
		}
	})
}

func monitoringAddonObj(status string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "harvesterhci.io/v1beta1", "kind": "Addon",
		"metadata": map[string]any{"name": monitoringAddon, "namespace": monitoringNS},
		"spec":     map[string]any{"enabled": false},
		"status":   map[string]any{"status": status},
	}}
}

func TestEnableMonitoring(t *testing.T) {
	ctx := context.Background()
	t.Run("patches and waits", func(t *testing.T) {
		target := newDyn(monitoringAddonObj("AddonDeploying"))
		s := testSeeder(newDyn(), &bytes.Buffer{})
		s.targets = func([]byte) (kubernetes.Interface, dynamic.Interface, error) {
			return k8sfake.NewClientset(), target, nil
		}
		var promCalls atomic.Int32
		s.promReady = func(context.Context, kubernetes.Interface) error {
			if promCalls.Add(1) < 2 {
				return errors.New("not ready")
			}
			return nil
		}
		go func() {
			time.Sleep(30 * time.Millisecond)
			a := monitoringAddonObj(addonDeployed)
			a.Object["spec"] = map[string]any{"enabled": true}
			_, _ = target.Resource(AddonGVR).Namespace(monitoringNS).Update(ctx, a, metav1.UpdateOptions{})
		}()
		if err := s.EnableMonitoring(ctx, []byte("KC")); err != nil {
			t.Fatal(err)
		}
		patched := false
		for _, a := range target.Actions() {
			patched = patched || a.GetVerb() == "patch"
		}
		if !patched || promCalls.Load() < 2 {
			t.Fatalf("patched %v prom calls %d", patched, promCalls.Load())
		}
	})
	t.Run("timeout", func(t *testing.T) {
		target := newDyn(monitoringAddonObj("AddonDeploying"))
		s := testSeeder(newDyn(), &bytes.Buffer{})
		s.MonitoringTimeout = 50 * time.Millisecond
		s.targets = func([]byte) (kubernetes.Interface, dynamic.Interface, error) {
			return k8sfake.NewClientset(), target, nil
		}
		s.promReady = func(context.Context, kubernetes.Interface) error { return nil }
		if err := s.EnableMonitoring(ctx, []byte("KC")); err == nil || !strings.Contains(err.Error(), "last status: AddonDeploying") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestDelete(t *testing.T) {
	ctx := context.Background()
	dyn := newDyn(seederCluster("hvperf-1", "hp-43", nil))
	s := testSeeder(dyn, &bytes.Buffer{})
	if err := s.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}
