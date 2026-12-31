// Package runner runs hvperf suites one `hvperf run` at a time (exclusive suites
// cannot share one) and writes each outcome to the results layout.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"

	apierrs "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// DefaultNamespaceTimeout bounds the wait for a terminating hvperf namespace.
const DefaultNamespaceTimeout = 15 * time.Minute

// nsPollInterval is how often the namespace wait polls; tests shorten it.
var nsPollInterval = 2 * time.Second

// Provisioner creates the target cluster (cluster.Seeder). Without one, Run uses
// the existing cluster in Kubeconfig.
type Provisioner interface {
	Preflight(ctx context.Context) error
	Create(ctx context.Context) error
	Wait(ctx context.Context) (kubeconfig []byte, err error)
	EnableMonitoring(ctx context.Context, kubeconfig []byte) error
	Delete(ctx context.Context) error
}

// cleanupTimeout bounds the cluster deletion, which runs even after ctx is canceled.
const cleanupTimeout = 20 * time.Minute

// Options configures Run. The string fields up to RunURL are required (Validate).
type Options struct {
	Config       string   // config.yaml
	Results      string   // results root, e.g. <repo>/results
	Hvperf       string   // hvperf binary
	Kubeconfig   string   // target cluster kubeconfig, passed to hvperf; written here when provisioning
	HvperfConfig string   // optional hvperf --config file
	Only         []string // checked suites; empty = all of config.yaml

	// meta.json values
	Version, ImageURL, HvperfCommit, Cluster, Inventory, RunURL string
	NodeCount                                                   int

	Provisioner Provisioner // nil = use the existing cluster in Kubeconfig
	KeepCluster bool        // do not delete the provisioned cluster
	DryRun      bool        // only select the suites and run the preflight

	Kube             kubernetes.Interface // target cluster, for the namespace wait; nil = built from Kubeconfig
	NamespaceTimeout time.Duration        // 0 = DefaultNamespaceTimeout
	Cooldown         *time.Duration       // overrides config.yaml when set
	Log              io.Writer
}

// Validate reports every missing required flag at once.
func (o Options) Validate() error {
	var missing []string
	for _, f := range []struct{ flag, v string }{
		{"--config", o.Config}, {"--results", o.Results}, {"--hvperf", o.Hvperf},
		{"--kubeconfig", o.Kubeconfig}, {"--version", o.Version}, {"--image-url", o.ImageURL},
		{"--hvperf-commit", o.HvperfCommit}, {"--cluster", o.Cluster}, {"--inventory", o.Inventory},
		{"--run-url", o.RunURL},
	} {
		if f.v == "" {
			missing = append(missing, f.flag)
		}
	}
	if o.NodeCount <= 0 {
		missing = append(missing, "--node-count")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required flags: %s", strings.Join(missing, ", "))
	}
	return nil
}

// Run selects the suites, provisions the cluster when o.Provisioner is set, and
// runs the suites in config order. A suite that fails, prints no valid JSON, or
// cannot start because the namespace is still terminating is recorded and the
// loop goes on; Run errors on setup, provisioning, cleanup or write failures.
// A provisioned cluster is deleted on every path unless KeepCluster.
func Run(ctx context.Context, o Options) (err error) {
	if err := o.Validate(); err != nil {
		return err
	}
	cfg, err := config.Load(o.Config)
	if err != nil {
		return err
	}
	run, warnings, err := config.Select(cfg, o.Only)
	for _, w := range warnings {
		_, _ = fmt.Fprintf(o.Log, "::warning::%s\n", w)
	}
	if err != nil {
		return err
	}
	cooldown := cfg.Cooldown
	if o.Cooldown != nil {
		cooldown = *o.Cooldown
	}
	_, _ = fmt.Fprintf(o.Log, "run suites %s, %s apart\n", strings.Join(run, ","), cooldown)
	if o.Provisioner != nil {
		if err := o.Provisioner.Preflight(ctx); err != nil {
			return err
		}
	}
	if o.DryRun {
		return nil
	}
	if o.Provisioner != nil {
		if err := o.Provisioner.Create(ctx); err != nil {
			return err
		}
		if !o.KeepCluster {
			defer func() {
				cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
				defer cancel()
				err = errors.Join(err, o.Provisioner.Delete(cctx))
			}()
		}
		if err := o.provision(ctx); err != nil {
			return err
		}
	}
	if o.Kube == nil {
		rc, err := clientcmd.BuildConfigFromFlags("", o.Kubeconfig)
		if err != nil {
			return err
		}
		if o.Kube, err = kubernetes.NewForConfig(rc); err != nil {
			return err
		}
	}
	nsTimeout := o.NamespaceTimeout
	if nsTimeout == 0 {
		nsTimeout = DefaultNamespaceTimeout
	}

	for i, s := range run {
		if i > 0 {
			_, _ = fmt.Fprintf(o.Log, "cooldown %s\n", cooldown)
			if err := sleep(ctx, cooldown); err != nil {
				return err
			}
		}
		m := results.Meta{
			HarvesterVersion: o.Version, ImageURL: o.ImageURL, HvperfCommit: o.HvperfCommit,
			Suite: s, Cluster: o.Cluster, Inventories: []string{o.Inventory}, NodeCount: o.NodeCount,
			RunURL: o.RunURL, StartedAt: now(),
		}
		var out []byte
		if err := waitNamespaceGone(ctx, o.Kube, suites.DefaultNamespace, nsTimeout, o.Log); err != nil {
			_, _ = fmt.Fprintf(o.Log, "::error::suite %s not run: %v\n", s, err)
			m.ExitCode = -1
		} else if out, m.ExitCode, err = o.hvperf(ctx, s); err != nil {
			return err
		}
		m.FinishedAt = now()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := results.Write(o.Results, m, out); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(o.Log, "suite %s: exit %d\n", s, m.ExitCode)
	}
	return nil
}

// provision waits for the created cluster, writes its kubeconfig and enables monitoring.
func (o Options) provision(ctx context.Context) error {
	kc, err := o.Provisioner.Wait(ctx)
	if err != nil {
		return err
	}
	if err := os.WriteFile(o.Kubeconfig, kc, 0o600); err != nil {
		return err
	}
	return o.Provisioner.EnableMonitoring(ctx, kc)
}

// hvperf runs one suite and returns its stdout and exit code. Only a failure to
// start hvperf is an error.
func (o Options) hvperf(ctx context.Context, suite string) ([]byte, int, error) {
	args := []string{"run", suite, "-o", "json", "--kubeconfig", o.Kubeconfig}
	if o.HvperfConfig != "" {
		args = append(args, "--config", o.HvperfConfig)
	}
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, o.Hvperf, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = o.Log
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return stdout.Bytes(), 0, nil
	case errors.As(err, &exitErr):
		return stdout.Bytes(), exitErr.ExitCode(), nil
	default:
		return nil, 0, fmt.Errorf("run %s: %w", o.Hvperf, err)
	}
}

// waitNamespaceGone blocks while name is terminating. hvperf refuses to start
// while its namespace from the previous suite is still terminating.
func waitNamespaceGone(ctx context.Context, c kubernetes.Interface, name string, timeout time.Duration, log io.Writer) error {
	deadline := time.Now().Add(timeout)
	logged := false
	for {
		ns, err := c.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
		if apierrs.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("get namespace %s: %w", name, err)
		}
		if ns.DeletionTimestamp == nil {
			return nil // active: hvperf reuses it
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("namespace %s is still being deleted after %s", name, timeout)
		}
		if !logged {
			_, _ = fmt.Fprintf(log, "waiting for namespace %s deletion\n", name)
			logged = true
		}
		if err := sleep(ctx, nsPollInterval); err != nil {
			return err
		}
	}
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

func now() time.Time { return time.Now().UTC().Truncate(time.Second) }
