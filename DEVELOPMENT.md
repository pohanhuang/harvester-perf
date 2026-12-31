# Development

Everything you need to know about developing and contributing to this project.

## Table of contents

- [Repository layout](#repository-layout)
- [Building](#building)
- [Benchmark CI](#benchmark-ci)
- [Adding a suite](#adding-a-suite)
  - [Kubernetes helpers](#kubernetes-helpers)
- [Design Abstraction](#design-abstraction)
  - [Test suites](#test-suites)
  - [Configuration](#configuration)
  - [Result types](#result-types)
  - [Errors](#errors)

## Repository layout

```
.
├── main.go                # entry point; blank-imports internal/suites to register built-ins
├── cmd/                   # cobra command tree (root, list, run, version) and k8s client setup
│   └── codegen/           # `make codegen` suite skeleton generator (dev helper, not part of the CLI)
├── pkg/suites/            # public API: Suite interface, registry, options, results, marshalling
├── pkg/k8s/               # cluster helpers the suites share: namespaces, jobs, exec, logs, pod monitors
├── internal/suites/
│   ├── density/           # vm-density suite
│   ├── etcd/              # etcd-benchmark suite
│   ├── network/           # network-benchmark suite (netperf, iperf3)
│   ├── nodes/             # node-capacity suite
│   ├── resourcefootprint/ # system-footprint suite
│   ├── storage/           # storage-kbench suite
│   └── options/           # GlobalOptions and the viper decode helpers for suite options structs
├── cmd/runner/, cmd/plotter/  # Benchmark CI: run suites on a seeder cluster, render the pages
├── internal/benchmark/    # Benchmark CI packages: cluster (seeder), runner, results, plot, config
├── hack/benchmark/        # config.yaml read by the runner and the plotter (see Benchmark CI)
├── skills/hvperf/         # agent skill shipped with the binary; references/METRICS.md explains the metrics
├── Dockerfile             # multi-stage: etcd tools + hvperf -> BCI base runtime
└── Makefile               # containerised build, test and tools targets
```

## Building

The Makefile runs the Go toolchain inside the SUSE BCI golang image, so Docker
is the only hard prerequisite.

```bash
make go/build     # compile ./dist/hvperf
make go/test      # go test -cover -race -shuffle=on ./...
make release      # clean dist/, build all, write ./dist-<CLI_VERSION>/hvperf-<CLI_VERSION>.tar.gz
```

`go/test` builds with `--output=type=cacheonly` so no untagged image is left
behind. This needs BuildKit (docker buildx); it is untested with
`DOCKER=podman`.

Useful overrides:

| Variable | Default | Purpose |
| --- | --- | --- |
| `IMAGE_PLATFORMS` | `linux/amd64` | Target platform for `go/build`, `go/test` and `dist/tools` (and `release`, through them) |
| `HVPERF_VERSION` | `0.0.1` | Version prefix; `CLI_VERSION` becomes `<version>+<short-sha>[-dirty]` |
| `BCI_GO_TAG` | `1.26` | Tag of `registry.suse.com/bci/golang` used to build and test |
| `ETCD_VERSION` | `v3.7.3` | etcd version the `dist/tools` target builds `etcdctl` and `benchmark` from |
| `NETPERF_VERSION` | pinned commit | netperf commit the `dist/tools` target builds `netperf` and `netserver` from |
| `IPERF3_VERSION` | `3.22` | iperf3 version the `dist/tools` target builds |

```bash
IMAGE_PLATFORMS=linux/arm64 make go/build
```

To build natively instead, Go 1.26+ works directly: `go build -o hvperf .`

## Benchmark CI

`.github/workflows/benchmark.yml` (manual `workflow_dispatch`) installs Harvester on bare metal
through [seeder](https://github.com/harvester/seeder), runs hvperf, and uploads the results and the
rendered pages as the run's artifacts. hvperf, `cmd/runner` and `cmd/plotter` are all built from the
dispatched ref, so the plotter always reads the result types of the hvperf that wrote them.

`cmd/runner` does the whole run in Go (`internal/benchmark/cluster` for seeder):

1. Preflight, before the hvperf build: the selected suites are in `hack/benchmark/config.yaml`,
   `<imageURL>/<version>/harvester-<version>-amd64.iso` exists, and the inventory is not used by
   another seeder `Cluster`.
2. Creates `Cluster` `hvperf-<run_id>` (1 node, inventory `hp-43`, namespace `tink-system`, values in
   the workflow `env`), waits for `clusterRunning` and `deploy/harvester`, and builds the cluster's
   admin kubeconfig from the RKE2 bootstrap CAs (seeder does not store one).
3. Enables `rancher-monitoring`, waits for Prometheus, then a 5 min warmup.
4. One `hvperf run <suite> -o json` per suite, `cooldown` apart, waiting while hvperf's namespace is
   still being deleted. A failed suite is recorded, not fatal.
5. Writes `results/release/<version>/<suite>/{result.json,meta.json}` and deletes the `Cluster` on
   every path, unless `keep-cluster`. A last step runs `runner --delete-only` in case the runner was
   killed.

`cmd/plotter` renders `results/` into static Plotly pages (`--out site`): an overview, one page per
suite with the versions on the X axis, and one page per server (`servers:` in the config plus what
node-capacity detected).

`meta.json` records `harvesterVersion`, `hvperfCommit`, `suite`, `cluster`,
`inventories`, `nodeCount`, `runURL`, `startedAt`, `finishedAt` and `exitCode`. `exitCode` is
hvperf's; it is 0 even when cases fail, so read `result.json` for the outcome. `result.json` is
missing when hvperf printed no valid JSON.

The results, pages and CI log are public, so lab addresses stay out of them
(`internal/benchmark/redact`): private IPv4 addresses (10/8, 172.16/12, 192.168/16) become `<ip>`
(a port stays: `https://<ip>:6443`) in `result.json`, `meta.json`, every rendered page, and every
runner and hvperf log line. The ISO server comes from a secret, and a test fails on a private address
in the benchmark sources, config, workflow or fixtures (fixtures use 192.0.2.0/24).

Setup:

- Self-hosted runner registered to this repo (labels in repo variable `RUNNER_LABELS`, a JSON
  array, default `["self-hosted","Linux","X64"]`), Docker with BuildKit, and network access to
  seeder, the ISO server and the installed cluster (VIP ports 9345 and 6443).
- Secret `SEEDER_KUBECONFIG`: the seeder management kubeconfig as is
  (`gh secret set SEEDER_KUBECONFIG < <file>`); written to `$RUNNER_TEMP` with mode 0600 at run time.
- Secret `IMAGE_URL`: the ISO base URL (`gh secret set IMAGE_URL -b 'http://<iso-server>/iso'`), used
  when the `imageURL` input is empty.

Limits: with one node, `network-benchmark` client and server share the node and etcd has a
single member, so those numbers are not cross-node. Artifacts expire, and the pages of one run show
only that run's version.

Tests: `go test ./internal/benchmark/... ./cmd/...` (part of `make go/test`); seeder, Kubernetes and
the RKE2 bootstrap endpoint are faked.

## Adding a suite

### Generate

```bash
make codegen SUITE_NAME=<name> PACKAGE_NAME=<pkg> DESCRIPTION="<text>"
```

`PACKAGE_NAME` is optional and defaults to `SUITE_NAME`. This runs
`cmd/codegen` on the host, not in the container, then `go fmt` and
`goimports` (install it first). It writes `internal/suites/<pkg>/suite.go` and
`doc.go`, and fails if either exists; in an existing package, `suite.go` is
still written before `doc.go` fails. Limits:

- A hyphenated name (`storage-new`) gives invalid Go identifiers; rename the
  types by hand. Without `PACKAGE_NAME`, it also gives an invalid package
  name. `Name()` returns the name lowercased.

### After generating

1. Blank-import the package from `internal/suites/register.go`. Codegen does
   not do this. Without it the suite never registers, and nothing warns you.
1. Set `Requirements()` and `IsExclusive()`.
1. Document the suite: the suite table and layout in this file, and
   `skills/hvperf/references/METRICS.md`.

### Conventions

The code does not enforce these.

- **Names.** `Name()` is the registry key. Two suites with the same `Name()`
  silently overwrite each other.
- **MissingPolicy.** Each `Requirement` has a `MissingPolicy`: `fail` means the
  suite or case errors when the requirement is missing (`WithError`); `skip`
  means the affected cases are skipped (`WithSkipped`). Nothing enforces the
  policy; `hvperf list` and AI agents only read it. Pick the value that matches
  your code.
- **runID and namespace.** `runID` is generated once per `hvperf run` and shared
  by every suite in it. Use it to name and label everything the suite creates,
  and echo it in the `SuiteResult`. Create resources in `namespace`. Honour
  `ctx` cancellation and delete what you create.
- **Case results.** Build each case with `NewCaseResult(name, start, end)` and
  the `With*` builders, not struct literals. Each call replaces its field;
  every builder except `WithRuntimeObjects` re-finalizes `State`.
  `WithSkipped` is terminal: no later error or result changes a skipped state.
  `WithError(nil)` does nothing, so an unchecked `err` is safe to pass. A case
  that cannot run for an environmental reason is skipped, not an error.
  `Objects` renders as `(Kind) namespace/name` in text output.
- **Option tags.** Give every user-settable field an explicit camelCase
  `yaml:"..."` tag. Tag fields users must not set (tool paths, remote copy
  dirs, output formats, container names) `yaml:"-"`, not `mapstructure:"-"`:
  the YAML encoder ignores `mapstructure`, so the field would leak into
  `hvperf config template`. Validate cross-field constraints after decoding.

### Kubernetes helpers

Before writing client-go code in a suite, check `pkg/k8s` for a shared helper.
Run `go doc -all ./pkg/k8s` for signatures and behaviour.

Never delete namespaces by hvperf labels. `EnsureNamespace` also labels a
namespace that already existed, such as one passed with `-n`. Helper pods run
privileged; read the pitfalls in `AGENTS.md` before you change their spec.

## Design Abstraction

### Test suites

Suites are either **exclusive** or non-exclusive. Exclusive suites impose stress
on the cluster through stress loaders such as `fio`, which may temporarily
degrade the cluster's overall performance and stability. They are therefore not
suitable to run alongside other suites, to avoid worsening the cluster's
condition; `hvperf run` rejects an exclusive suite combined with any other
suite. The flag is reported by `hvperf list`, along with each suite's
requirements.

| Suite | Exclusive | What it does |
| --- | --- | --- |
| `node-capacity` | no | Assess node resource capacity: per-node OS info and disk info via a privileged `hostPID` daemonset. |
| `etcd-benchmark` | yes | Exercises the cluster's etcd from a privileged `hostNetwork` job pod. |
| `system-footprint` | no | Measures the cluster's resource footprint: per-namespace CPU/memory usage and requests, host memory, and node allocatable, via Prometheus queries. |
| `vm-density` | yes | Import a VM image, ramp up VMs concurrently until failure, and record VMI boot-latency percentiles (p50/p95/p99). |
| `network-benchmark` | yes | Run netperf `TCP_STREAM`, `TCP_CRR`, `TCP_RR`, `UDP_STREAM` and `UDP_RR`, then iperf3 `TCP_STREAM` and `UDP_STREAM`, between a server and a client job pod (pod network, same or different nodes), recording throughput and latency. The `netperf`/`netserver`/`iperf3` binaries are copied into the pods from the tools directory. |
| `storage-kbench` | yes | Run Longhorn's `kbench` job against a fresh PVC to benchmark bandwidth, IOPS and latency, then read the matching Longhorn metrics from Prometheus. |

### Configuration

Options are read with [viper](https://github.com/spf13/viper) and decoded into
each suite's typed options struct.

- `hvperf run --config <file>` loads the YAML file in `PersistentPreRunE`
  (`cmd/run.go`). Top-level keys must be `global` or a registered suite
  `Name()`; `validateConfig` rejects anything else before any suite runs.
- The CLI sets `toolsDir` and `outputFormat` with `viper.Set`. They are not
  accepted in the file (they fail `validateConfig` as unknown keys).
- When a suite runs, its `New<X>Options(suiteName, ...)` starts from the defaults,
  decodes the `global` section, then the suite's own section.
- `options.DecodeKey` sets `ErrorUnused`: an unknown key in a section is an
  error (`has invalid keys: ...`). The decoder reads the `mapstructure` tag,
  then the `yaml` tag (`TagNames`), and uses the first one that is set. So a
  field tagged `yaml:"-"` is rejected too, and the embedded `GlobalOptions`
  keeps its `mapstructure:",squash"`. Keys match tag names case-insensitively;
  separators are not normalized, so `test-size` does not match `testSize`.
- Decode hooks convert strings to `resource.Quantity` (an empty string gives a
  zero Quantity), durations (`30s`), and comma-separated slices.
- Section keys and value types are only checked when the suite decodes them,
  so a bad key in a later suite fails after earlier suites have run.

### Result types

A `SuiteResult` holds one `CaseResult` per check the suite ran. Each
`CaseResult` records what it did in whichever of these it produced —
a case can populate more than one:

| Type | Use it for |
| --- | --- |
| `CmdResult` | The result of executing a command in a test case — e.g. `exec`-ing into a helper pod. `Stdout`/`Stderr` hold the command's output streams. |
| `MetricResult` | The result of a Prometheus query run in a test case — e.g. reading etcd metrics after a benchmark. `Samples` holds the returned vector, `Warnings` any promclient warnings. |
| `PodLogResult` | The logs of a pod in a test case — e.g. the `kbench` job pod's output. `Subject` names the pod, `Logs` holds its output. |
| `K8sResourceResult` | The result of querying Kubernetes/node resources in a test case — e.g. `node-capacity`'s per-node OS and disk info. `Data` is a flat map of the resource's spec/status attributes. |

### Errors

Every result type carries its own `Err`, at a different scope:

| Field | Scope |
| --- | --- |
| `SuiteResult.Err` | The suite itself failed outside any single case — e.g. setup or cleanup shared by the whole suite. |
| `CaseResult.Err` | The case failed outside a specific command/query — e.g. a namespace or daemonset never became ready. Setting it marks the case errored immediately, before its `CmdResults`/`MetricResults`/`K8sResourceResults` are even considered. |
| `CmdResult.Err` | One `exec`'d command failed. |
| `MetricResult.Err` | One Prometheus query failed. |
| `PodLogResult.Err` | Fetching one pod's logs failed. |
| `K8sResourceResult.Err` | One resource query failed (this is the one `error`-typed field; the others are `string`). |

`CaseResult.FinalizeState()` rolls all of the above up into the case's
`State`: any non-empty `Err`, or any error in `CmdResults`, `MetricResults`,
`PodLogResults`, or `K8sResourceResults`, marks the case `CaseResultStateErrored`.
`NewCaseResult` and the `With*` builders call it for you.
