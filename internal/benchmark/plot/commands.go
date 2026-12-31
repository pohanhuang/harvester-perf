package plot

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/harvester/hvperf/pkg/suites"
)

// Tool payloads are decoded from hvperf's CmdResult.Stdout; these are not
// replacement definitions for the hvperf result types. Only the headline
// numbers are charted; everything else stays in result.json.
func (c *collector) command(suite, caseName, version string, cmd *suites.CmdResult) {
	var obj map[string]any
	_ = json.Unmarshal([]byte(cmd.Stdout), &obj)
	switch suite {
	case "storage-kbench":
		c.fio(version, obj)
	case "network-benchmark":
		if test, ok := strings.CutPrefix(caseName, "netperf "); ok {
			c.netperf(test, version, cmd.Stdout)
		}
		if test, ok := strings.CutPrefix(caseName, "iperf3 "); ok {
			c.iperf3(test, version, obj)
		}
	case "etcd-benchmark":
		c.etcdPerfdash(caseName, version, cmd.Cmd, obj)
		if strings.Contains(cmd.Cmd, "endpoint ") {
			c.etcdEndpoint(version, cmd.Stdout)
		}
		if strings.Contains(cmd.Cmd, "check perf") {
			c.etcdCheckPerf(version, cmd.Stdout)
		}
	}
}

func num(m map[string]any, key string) (float64, bool) {
	v, ok := m[key].(float64)
	return v, ok
}

func obj(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

// fio: kbench names each job for what it measures (rand-read-iops,
// seq-write-bandwidth, rand-read-lat), so each job adds one line to that chart.
func (c *collector) fio(version string, out map[string]any) {
	jobs, _ := out["jobs"].([]any)
	for _, raw := range jobs {
		job, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if n, _ := num(job, "error"); n != 0 {
			continue
		}
		name, _ := job["jobname"].(string)
		var active []string
		for _, dir := range []string{"read", "write", "trim"} {
			if n, _ := num(obj(job, dir), "total_ios"); n > 0 {
				active = append(active, dir)
			}
		}
		for _, dir := range active {
			d, trace := obj(job, dir), name
			if len(active) > 1 { // mixed read/write job
				trace += " " + dir
			}
			switch {
			case strings.HasSuffix(name, "-bandwidth") || strings.HasSuffix(name, "-bw"):
				if v, ok := num(d, "bw_bytes"); ok {
					c.add("Bandwidth", "MiB/s", trace, version, v*mib)
				}
			case strings.HasSuffix(name, "-lat") || strings.HasSuffix(name, "-latency"):
				clat := obj(d, "clat_ns")
				if v, ok := num(clat, "mean"); ok {
					c.add("Completion latency", "ms", trace+" mean", version, v/1e6)
				}
				if v, ok := num(obj(clat, "percentile"), "99.000000"); ok {
					c.add("Completion latency", "ms", trace+" p99", version, v/1e6)
				}
			default:
				if v, ok := num(d, "iops"); ok {
					c.add("IOPS", "IOPS", trace, version, v)
				}
			}
		}
	}
}

func (c *collector) netperf(test, version, text string) {
	fields := map[string]float64{}
	units := ""
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "THROUGHPUT_UNITS" {
			units = v
			continue
		}
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 { // -1 = unsupported counter
			fields[k] = f
		}
	}
	if v, ok := fields["THROUGHPUT"]; ok {
		switch units {
		case "10^6bits/s":
			c.add("netperf throughput", "Mbit/s", test, version, v)
		case "10^9bits/s":
			c.add("netperf throughput", "Mbit/s", test, version, v*1000)
		case "10^3bits/s":
			c.add("netperf throughput", "Mbit/s", test, version, v/1000)
		case "Trans/s":
			c.add("netperf transaction rate", "trans/s", test, version, v)
		default:
			c.add("netperf throughput", units, test, version, v)
		}
	}
	for _, p := range []string{"P50", "P99"} {
		if v, ok := fields[p+"_LATENCY"]; ok {
			c.add("netperf latency", "µs", test+" "+strings.ToLower(p), version, v)
		}
	}
}

func (c *collector) iperf3(test, version string, out map[string]any) {
	end := obj(out, "end")
	if v, ok := num(obj(end, "sum_received"), "bits_per_second"); ok {
		c.add("iperf3 throughput", "Gbit/s", test, version, v/1e9)
	}
	if v, ok := num(obj(end, "sum_sent"), "retransmits"); ok { // TCP only
		c.add("iperf3 TCP retransmits", "count", test, version, v)
	}
	if udp := obj(end, "sum"); udp != nil { // UDP only
		if v, ok := num(udp, "lost_percent"); ok {
			c.add("iperf3 UDP packet loss", "%", test, version, v)
		}
		if v, ok := num(udp, "jitter_ms"); ok {
			c.add("iperf3 UDP jitter", "ms", test, version, v)
		}
	}
}

var (
	consistency = regexp.MustCompile(`--consistency\s+([ls])\b`)
	benchMode   = regexp.MustCompile(`\(([^)]+)\)`)
	checkPerf   = regexp.MustCompile(`(Throughput is|Slowest request took|Stddev is)\s+([0-9.eE+\-]+)`)
)

// etcdPerfdash: one chart per mode/operation, one line per percentile.
func (c *collector) etcdPerfdash(caseName, version, cmd string, out map[string]any) {
	items, _ := out["dataItems"].([]any)
	mode := caseName
	if m := benchMode.FindStringSubmatch(caseName); m != nil {
		mode = strings.ToUpper(m[1][:1]) + m[1][1:]
	}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		op, _ := obj(item, "labels")["Operation"].(string)
		if m := consistency.FindStringSubmatch(cmd); m != nil {
			op += map[string]string{"l": " (linearizable)", "s": " (serializable)"}[m[1]]
		}
		unit, _ := item["unit"].(string)
		data := obj(item, "data")
		keys := make([]string, 0, len(data))
		for k := range data {
			keys = append(keys, k)
		}
		sort.Strings(keys) // Perc50, Perc90, Perc99
		for _, k := range keys {
			if v, ok := num(data, k); ok {
				c.add(mode+" "+op+" latency", unit, "p"+strings.TrimPrefix(k, "Perc"), version, v)
			}
		}
	}
}

func (c *collector) etcdEndpoint(version, text string) {
	var endpoints []map[string]any
	if json.Unmarshal([]byte(text), &endpoints) != nil {
		return
	}
	for _, e := range endpoints {
		status := obj(e, "Status")
		if v, ok := num(status, "dbSize"); ok {
			c.add("etcd database size", "MiB", "size", version, v*mib)
		}
		if v, ok := num(status, "dbSizeInUse"); ok {
			c.add("etcd database size", "MiB", "in use", version, v*mib)
		}
		if took, ok := e["took"].(string); ok {
			if d, err := time.ParseDuration(took); err == nil {
				c.add("etcd health check latency", "ms", "latency", version, float64(d)/float64(time.Millisecond))
			}
		}
	}
}

func (c *collector) etcdCheckPerf(version, text string) {
	for _, m := range checkPerf.FindAllStringSubmatch(text, -1) {
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		switch m[1] {
		case "Throughput is":
			c.add("etcd check perf throughput", "writes/s", "throughput", version, v)
		case "Slowest request took":
			c.add("etcd check perf latency", "ms", "slowest", version, v*1000)
		case "Stddev is":
			c.add("etcd check perf latency", "ms", "stddev", version, v*1000)
		}
	}
}
