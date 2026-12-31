package plot

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/results"
	"k8s.io/apimachinery/pkg/api/resource"
)

// suiteAbout is the home page's one-line summary of each hvperf suite.
var suiteAbout = map[string]string{
	"node-capacity":     "CPU, memory, storage and pod capacity of each node",
	"system-footprint":  "CPU and memory used and requested by the Harvester system namespaces",
	"vm-density":        "How many VMs a node runs before it saturates, and what running them costs the system",
	"storage-kbench":    "IOPS, bandwidth and latency of a Longhorn volume (kbench/fio)",
	"etcd-benchmark":    "etcd read/write latency and throughput",
	"network-benchmark": "Pod-to-pod network throughput and latency (netperf, iperf3)",
}

type homeData struct {
	nav
	Rows []homeRow
}

type homeRow struct{ Suite, About, Versions, LastRun string }

func homePage(n nav, bySuite map[string]map[string]results.Run) homeData {
	d := homeData{nav: n}
	for _, s := range n.Suites {
		versions := sortedVersions(bySuite[s])
		row := homeRow{Suite: s, About: suiteAbout[s], Versions: versions[0]}
		if len(versions) > 1 {
			row.Versions = fmt.Sprintf("%s – %s (%d)", versions[0], versions[len(versions)-1], len(versions))
		}
		var last time.Time
		for _, r := range bySuite[s] {
			if r.Meta.StartedAt.After(last) {
				last = r.Meta.StartedAt
			}
		}
		row.LastRun = last.UTC().Format("2006-01-02 15:04")
		d.Rows = append(d.Rows, row)
	}
	return d
}

// serverNames is every inventory that ran something or has recorded facts.
func serverNames(cfg *config.Config, runs []results.Run) []string {
	seen := map[string]bool{}
	for name := range cfg.Servers {
		seen[name] = true
	}
	for _, r := range runs {
		for _, inv := range r.Meta.Inventories {
			seen[inv] = true
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

type serverData struct {
	nav
	Recorded  [][2]string // sorted key, value
	Detected  []detectedRow
	Disks     []disk
	DiskFrom  string // version the disk list comes from
	HasRecord bool
}

type detectedRow struct{ Version, OS, Kernel, Kubelet, CPU, Memory string }

type disk struct{ Name, Size, Model, Kind string }

// serverPage shows what people recorded in config.yaml and what node-capacity
// detected on each version this server ran.
func serverPage(n nav, recorded map[string]string, runs []results.Run) serverData {
	name := n.Title
	d := serverData{nav: n, HasRecord: len(recorded) > 0}
	keys := make([]string, 0, len(recorded))
	for k := range recorded {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		d.Recorded = append(d.Recorded, [2]string{k, recorded[k]})
	}

	byVersion := map[string]results.Run{}
	for _, r := range runs {
		if r.Suite == "node-capacity" && slices.Contains(r.Meta.Inventories, name) {
			byVersion[r.Version] = r
		}
	}
	for _, v := range sortedVersions(byVersion) {
		r := byVersion[v]
		// one-node runs: everything is this server; else match the node name
		mine := func(node string) bool {
			return len(r.Meta.Inventories) == 1 || node == name || strings.HasPrefix(node, name+"-")
		}
		for _, sr := range r.Result {
			for _, c := range sr.Results {
				if c == nil {
					continue
				}
				for _, kr := range c.K8sResourceResults {
					if kr == nil || kr.Err != "" || kr.Resource != "node" || !mine(kr.Subject) {
						continue
					}
					row := detectedRow{Version: v, OS: kr.Data["os.image"], Kernel: kr.Data["kernel.version"], Kubelet: kr.Data["kubelet.version"]}
					if q, err := resource.ParseQuantity(kr.Data["cpu.capacity"]); err == nil {
						row.CPU = formatValue(q.AsApproximateFloat64())
					}
					if q, err := resource.ParseQuantity(kr.Data["memory.capacity"]); err == nil {
						row.Memory = formatValue(q.AsApproximateFloat64()*gib) + " GiB"
					}
					d.Detected = append(d.Detected, row)
				}
				for _, cmd := range c.CmdResults {
					if cmd != nil && cmd.Err == "" && strings.Contains(cmd.Cmd, "lsblk") && mine(cmd.Node) {
						if disks := physicalDisks(cmd.Stdout); len(disks) > 0 {
							d.Disks, d.DiskFrom = disks, v // the newest version wins
						}
					}
				}
			}
		}
	}
	return d
}

// physicalDisks reads `lsblk -J` and keeps whole disks, without Longhorn
// volumes (attached over iSCSI as model VIRTUAL-DISK) or loop devices.
func physicalDisks(lsblk string) []disk {
	var out struct {
		BlockDevices []struct {
			Name, Size, Type string
			Model            *string
			Rota             bool
		} `json:"blockdevices"`
	}
	if json.Unmarshal([]byte(lsblk), &out) != nil {
		return nil
	}
	var disks []disk
	for _, b := range out.BlockDevices {
		model := ""
		if b.Model != nil {
			model = strings.TrimSpace(*b.Model)
		}
		if b.Type != "disk" || model == "VIRTUAL-DISK" {
			continue
		}
		kind := "SSD"
		if b.Rota {
			kind = "HDD"
		}
		disks = append(disks, disk{Name: b.Name, Size: b.Size, Model: model, Kind: kind})
	}
	return disks
}
