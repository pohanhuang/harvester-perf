// Command runner runs the hvperf benchmark and writes results/release/<version>/<suite>/.
//
// With --seeder-kubeconfig it does the whole run: preflight, install Harvester on
// bare metal through seeder, wait, enable monitoring, run the suites, and delete
// the cluster. Without it, it runs the suites on the cluster in --kubeconfig.
// It does no git operations.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/harvester/hvperf/internal/benchmark/cluster"
	"github.com/harvester/hvperf/internal/benchmark/redact"
	"github.com/harvester/hvperf/internal/benchmark/runner"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
)

// main writes every log line through redact.Writer: the CI log is public and
// would otherwise show lab addresses (node, VIP, ISO server) from seeder,
// client-go and hvperf.
func main() {
	log := &redact.Writer{W: os.Stderr}
	err := run(os.Args[1:], log)
	_ = log.Close()
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "::error::runner: %s\n", redact.String(err.Error()))
		os.Exit(1)
	}
}

func run(args []string, log io.Writer) error {
	var (
		o              runner.Options
		s              cluster.Seeder
		only, seederKC string
		deleteOnly     bool
	)
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	fs.StringVar(&o.Config, "config", "", "config.yaml")
	fs.StringVar(&o.Results, "results", "", "results root (writes <results>/release/...)")
	fs.StringVar(&o.Hvperf, "hvperf", "", "hvperf binary")
	fs.StringVar(&o.Kubeconfig, "kubeconfig", "", "target cluster kubeconfig (written here when provisioning)")
	fs.StringVar(&o.HvperfConfig, "hvperf-config", "", "hvperf --config file (optional)")
	fs.StringVar(&only, "only", "", "comma-separated suites to run; empty = all of config.yaml")
	fs.StringVar(&o.Version, "version", "", "Harvester version")
	fs.StringVar(&o.ImageURL, "image-url", "", "ISO base URL")
	fs.StringVar(&o.HvperfCommit, "hvperf-commit", "", "harvester-perf commit hvperf was built from")
	fs.StringVar(&o.Cluster, "cluster", "", "seeder Cluster name")
	fs.StringVar(&o.Inventory, "inventory", "", "seeder inventory")
	fs.IntVar(&o.NodeCount, "node-count", 0, "cluster node count")
	fs.StringVar(&o.RunURL, "run-url", "", "CI run URL")
	fs.DurationVar(&o.NamespaceTimeout, "namespace-timeout", runner.DefaultNamespaceTimeout, "max wait for a terminating hvperf namespace")
	fs.BoolVar(&o.DryRun, "dry-run", false, "only select the suites (and run the preflight when provisioning), then exit")

	fs.StringVar(&seederKC, "seeder-kubeconfig", "", "seeder management kubeconfig; set to provision the cluster")
	fs.StringVar(&s.Namespace, "seeder-namespace", "tink-system", "seeder namespace")
	fs.StringVar(&s.AddressPool, "address-pool", "", "seeder AddressPool for the node and VIP")
	fs.IntVar(&s.VLANID, "vlan-id", 0, "cluster VLAN ID")
	fs.StringVar(&s.RunID, "run-id", "", "run ID label on the Cluster")
	fs.DurationVar(&s.MonitoringWarmup, "monitoring-warmup", 0, "wait after Prometheus is ready (default 5m)")
	fs.BoolVar(&o.KeepCluster, "keep-cluster", false, "do not delete the provisioned cluster")
	fs.BoolVar(&deleteOnly, "delete-only", false, "only delete --cluster (cleanup after a killed run)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	for _, x := range strings.Split(only, ",") {
		if x = strings.TrimSpace(x); x != "" {
			o.Only = append(o.Only, x)
		}
	}
	o.Log = log
	o.ImageURL = strings.TrimSuffix(o.ImageURL, "/") // seeder joins "<imageURL>/<version>/..."

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if seederKC != "" {
		rc, err := clientcmd.BuildConfigFromFlags("", seederKC)
		if err != nil {
			return err
		}
		if s.Dyn, err = dynamic.NewForConfig(rc); err != nil {
			return err
		}
		s.Name, s.Version, s.ImageURL, s.Inventory, s.Log = o.Cluster, o.Version, o.ImageURL, o.Inventory, log
		if deleteOnly {
			if s.Name == "" {
				return fmt.Errorf("--delete-only needs --cluster")
			}
			return s.Delete(ctx)
		}
		if s.AddressPool == "" || s.VLANID == 0 {
			return fmt.Errorf("provisioning needs --address-pool and --vlan-id")
		}
		o.Provisioner = &s
	} else if deleteOnly {
		return fmt.Errorf("--delete-only needs --seeder-kubeconfig")
	}
	return runner.Run(ctx, o)
}
