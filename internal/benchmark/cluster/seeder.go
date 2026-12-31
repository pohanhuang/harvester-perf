// Package cluster installs Harvester on bare metal through seeder, builds the
// installed cluster's kubeconfig, enables monitoring, and deletes the cluster.
// Seeder and Harvester objects are handled as unstructured: importing
// github.com/harvester/seeder would pull its client-go v12 requirement.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

var (
	// ClusterGVR is seeder's Cluster (metal.harvesterhci.io/v1alpha1).
	ClusterGVR = schema.GroupVersionResource{Group: "metal.harvesterhci.io", Version: "v1alpha1", Resource: "clusters"}
	// AddonGVR is Harvester's Addon (harvesterhci.io/v1beta1).
	AddonGVR = schema.GroupVersionResource{Group: "harvesterhci.io", Version: "v1beta1", Resource: "addons"}
)

const (
	runIDLabel        = "hvperf.harvesterhci.io/run-id"
	monitoringNS      = "cattle-monitoring-system"
	monitoringAddon   = "rancher-monitoring"
	clusterRunning    = "clusterRunning"
	addonDeployed     = "AddonDeploySuccessful"
	deleteTimeout     = 15 * time.Minute
	kubeconfigTTL     = 7 * 24 * time.Hour
	rke2BootstrapPort = 9345
	kubeAPIPort       = 6443
)

// Seeder drives one benchmark cluster. Zero durations take the defaults in
// withDefaults.
type Seeder struct {
	Dyn         dynamic.Interface // seeder management cluster
	HTTP        *http.Client
	Namespace   string // seeder namespace, e.g. tink-system
	Name        string // Cluster name
	RunID       string
	Version     string
	ImageURL    string
	Inventory   string
	AddressPool string
	VLANID      int

	Poll, InstallTimeout, HarvesterTimeout, MonitoringTimeout, MonitoringWarmup time.Duration
	Log                                                                         io.Writer

	// test seams
	kubeconfig func(ctx context.Context, addr, token string) ([]byte, error)
	targets    func(kubeconfig []byte) (kubernetes.Interface, dynamic.Interface, error)
	promReady  func(ctx context.Context, kube kubernetes.Interface) error
}

func (s *Seeder) withDefaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&s.Poll, 30*time.Second)
	def(&s.InstallTimeout, 90*time.Minute)
	def(&s.HarvesterTimeout, 30*time.Minute)
	def(&s.MonitoringTimeout, 30*time.Minute)
	def(&s.MonitoringWarmup, 5*time.Minute)
	if s.HTTP == nil {
		s.HTTP = http.DefaultClient
	}
	if s.Log == nil {
		s.Log = io.Discard
	}
	if s.kubeconfig == nil {
		s.kubeconfig = func(ctx context.Context, addr, token string) ([]byte, error) {
			return Kubeconfig(ctx, s.HTTP, s.Name, addr, token, rke2BootstrapPort, kubeAPIPort, kubeconfigTTL)
		}
	}
	if s.targets == nil {
		s.targets = targetClients
	}
	if s.promReady == nil {
		s.promReady = prometheusReady
	}
}

// Preflight fails fast, before anything is applied to seeder, when the ISO is
// missing (listing the available versions) or the inventory is in use. It trims
// a trailing / from ImageURL: seeder joins "<imageURL>/<version>/...".
func (s *Seeder) Preflight(ctx context.Context) error {
	s.withDefaults()
	s.ImageURL = strings.TrimSuffix(s.ImageURL, "/")
	iso := fmt.Sprintf("%s/%s/harvester-%s-amd64.iso", s.ImageURL, s.Version, s.Version)
	if err := s.head(ctx, iso); err != nil {
		dirs := s.listDirs(ctx, s.ImageURL+"/")
		if dirs == "" {
			dirs = "<cannot list " + s.ImageURL + "/>"
		}
		return fmt.Errorf("ISO not found: %s (%v); available: %s", iso, err, dirs)
	}
	list, err := s.Dyn.Resource(ClusterGVR).Namespace(s.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list seeder Clusters: %w", err)
	}
	var users []string
	for _, c := range list.Items {
		nodes, _, _ := unstructured.NestedSlice(c.Object, "spec", "nodes")
		for _, n := range nodes {
			inv, _, _ := unstructured.NestedString(asMap(n), "inventoryReference", "name")
			if inv == s.Inventory {
				users = append(users, c.GetName())
				break
			}
		}
	}
	if len(users) > 0 {
		return fmt.Errorf("inventory %s is used by Cluster(s) in %s: %s", s.Inventory, s.Namespace, strings.Join(users, " "))
	}
	return nil
}

func (s *Seeder) head(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return err
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return nil
}

var hrefDir = regexp.MustCompile(`href="([^"/?]+)/"`)

func (s *Seeder) listDirs(ctx context.Context, url string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return ""
	}
	//nolint: errcheck
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	seen := map[string]bool{}
	for _, m := range hrefDir.FindAllStringSubmatch(string(body), -1) {
		seen[m[1]] = true
	}
	dirs := make([]string, 0, len(seen))
	for d := range seen {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return strings.Join(dirs, " ")
}

// Create applies the seeder Cluster for one run (1 node).
func (s *Seeder) Create(ctx context.Context) error {
	s.withDefaults()
	ref := func(name string) map[string]any { return map[string]any{"name": name, "namespace": s.Namespace} }
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": ClusterGVR.GroupVersion().String(),
		"kind":       "Cluster",
		"metadata": map[string]any{
			"name": s.Name, "namespace": s.Namespace,
			"labels": map[string]any{runIDLabel: s.RunID},
		},
		"spec": map[string]any{
			"version":  s.Version,
			"imageURL": s.ImageURL,
			"clusterConfig": map[string]any{
				"nameservers": []any{"1.1.1.1", "8.8.8.8"},
				"vlanID":      int64(s.VLANID),
				"wipeDisks":   true,
			},
			"nodes": []any{map[string]any{
				"inventoryReference":   ref(s.Inventory),
				"addressPoolReference": ref(s.AddressPool),
			}},
			"vipConfig": map[string]any{"addressPoolReference": ref(s.AddressPool)},
		},
	}}
	if _, err := s.Dyn.Resource(ClusterGVR).Namespace(s.Namespace).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("create Cluster %s: %w", s.Name, err)
	}
	_, _ = fmt.Fprintf(s.Log, "created Cluster %s/%s (%s on %s)\n", s.Namespace, s.Name, s.Version, s.Inventory)
	return nil
}

// Wait waits until seeder reports clusterRunning, then until the cluster's
// kubeconfig works and deploy/harvester is rolled out. It returns the kubeconfig.
func (s *Seeder) Wait(ctx context.Context) ([]byte, error) {
	s.withDefaults()
	last := ""
	var addr, token string
	err := s.poll(ctx, s.InstallTimeout, func(ctx context.Context) (bool, error) {
		c, err := s.Dyn.Resource(ClusterGVR).Namespace(s.Namespace).Get(ctx, s.Name, metav1.GetOptions{})
		if err != nil {
			return false, nil // seeder hiccups are retried until the deadline
		}
		st, _, _ := unstructured.NestedString(c.Object, "status", "status")
		if st != last {
			_, _ = fmt.Fprintf(s.Log, "Cluster %s: %s\n", s.Name, orNone(st))
			last = st
		}
		addr, _, _ = unstructured.NestedString(c.Object, "status", "clusterAddress")
		token, _, _ = unstructured.NestedString(c.Object, "status", "token")
		return st == clusterRunning, nil
	})
	if err != nil {
		return nil, fmt.Errorf("timed out after %s waiting for Cluster %s to be %s (last status: %s)", s.InstallTimeout, s.Name, clusterRunning, orNone(last))
	}
	if addr == "" || token == "" {
		return nil, fmt.Errorf("cluster %s is %s but has no status.clusterAddress or status.token", s.Name, clusterRunning)
	}

	var kubeconfig []byte
	var lastErr error
	err = s.poll(ctx, s.HarvesterTimeout, func(ctx context.Context) (bool, error) {
		kubeconfig, lastErr = s.kubeconfig(ctx, addr, token)
		if lastErr != nil {
			return false, nil
		}
		kube, _, err := s.targets(kubeconfig)
		if err != nil {
			return false, err
		}
		d, err := kube.AppsV1().Deployments("harvester-system").Get(ctx, "harvester", metav1.GetOptions{})
		if err != nil {
			lastErr = err
			return false, nil
		}
		lastErr = fmt.Errorf("deploy/harvester not rolled out")
		return rolledOut(d), nil
	})
	if err != nil {
		return nil, fmt.Errorf("timed out after %s waiting for deploy/harvester on Cluster %s: %v", s.HarvesterTimeout, s.Name, lastErr)
	}
	_, _ = fmt.Fprintf(s.Log, "Harvester is up on %s\n", addr)
	return kubeconfig, nil
}

func rolledOut(d *appsv1.Deployment) bool {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	st := d.Status
	return st.ObservedGeneration >= d.Generation && st.UpdatedReplicas == want &&
		st.AvailableReplicas == want && st.Replicas == want
}

// EnableMonitoring enables the rancher-monitoring add-on (system-footprint and
// vm-density query Prometheus), waits until it is deployed and Prometheus answers
// through the API server proxy hvperf uses, then waits MonitoringWarmup so 5m
// rate() windows have data.
func (s *Seeder) EnableMonitoring(ctx context.Context, kubeconfig []byte) error {
	s.withDefaults()
	kube, dyn, err := s.targets(kubeconfig)
	if err != nil {
		return err
	}
	addons := dyn.Resource(AddonGVR).Namespace(monitoringNS)
	if _, err := addons.Patch(ctx, monitoringAddon, types.MergePatchType, []byte(`{"spec":{"enabled":true}}`), metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("enable add-on %s: %w", monitoringAddon, err)
	}
	last := ""
	err = s.poll(ctx, s.MonitoringTimeout, func(ctx context.Context) (bool, error) {
		a, err := addons.Get(ctx, monitoringAddon, metav1.GetOptions{})
		if err != nil {
			return false, nil
		}
		st, _, _ := unstructured.NestedString(a.Object, "status", "status")
		if st != last {
			_, _ = fmt.Fprintf(s.Log, "Addon %s: %s\n", monitoringAddon, orNone(st))
			last = st
		}
		return st == addonDeployed && s.promReady(ctx, kube) == nil, nil
	})
	if err != nil {
		return fmt.Errorf("timed out after %s waiting for add-on %s and Prometheus (last status: %s)", s.MonitoringTimeout, monitoringAddon, orNone(last))
	}
	_, _ = fmt.Fprintf(s.Log, "Prometheus ready; warming up %s\n", s.MonitoringWarmup)
	return sleep(ctx, s.MonitoringWarmup)
}

// Delete deletes the Cluster (seeder then wipes the node) and waits until it is gone.
// A missing Cluster is not an error.
func (s *Seeder) Delete(ctx context.Context) error {
	s.withDefaults()
	clusters := s.Dyn.Resource(ClusterGVR).Namespace(s.Namespace)
	if err := clusters.Delete(ctx, s.Name, metav1.DeleteOptions{}); err != nil && !apierrs.IsNotFound(err) {
		return fmt.Errorf("delete Cluster %s: %w", s.Name, err)
	}
	err := s.poll(ctx, deleteTimeout, func(ctx context.Context) (bool, error) {
		_, err := clusters.Get(ctx, s.Name, metav1.GetOptions{})
		return apierrs.IsNotFound(err), nil
	})
	if err != nil {
		return fmt.Errorf("timed out after %s waiting for Cluster %s deletion", deleteTimeout, s.Name)
	}
	_, _ = fmt.Fprintf(s.Log, "deleted Cluster %s/%s\n", s.Namespace, s.Name)
	return nil
}

func (s *Seeder) poll(ctx context.Context, timeout time.Duration, cond wait.ConditionWithContextFunc) error {
	return wait.PollUntilContextTimeout(ctx, s.Poll, timeout, true, cond)
}

func targetClients(kubeconfig []byte) (kubernetes.Interface, dynamic.Interface, error) {
	rc, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, nil, err
	}
	kube, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, nil, err
	}
	dyn, err := dynamic.NewForConfig(rc)
	if err != nil {
		return nil, nil, err
	}
	return kube, dyn, nil
}

func prometheusReady(ctx context.Context, kube kubernetes.Interface) error {
	_, err := kube.CoreV1().Services(monitoringNS).
		ProxyGet("http", "rancher-monitoring-prometheus", strconv.Itoa(9090), "/-/ready", nil).DoRaw(ctx)
	return err
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func orNone(s string) string {
	if s == "" {
		return "<none>"
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
