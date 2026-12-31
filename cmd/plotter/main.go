// Command plotter renders results/release/... into release/<suite>/index.html.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/plot"
	"github.com/harvester/hvperf/internal/benchmark/results"
)

func main() {
	fs := flag.NewFlagSet("plotter", flag.ExitOnError)
	cfgPath := fs.String("config", "hack/benchmark/config.yaml", "benchmark config.yaml")
	resultsDir := fs.String("results", "results", "results root (reads <results>/release/...)")
	out := fs.String("out", "release", "output directory")
	_ = fs.Parse(os.Args[1:])
	if err := run(*cfgPath, *resultsDir, *out); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "::error::render failed: %v\n", err)
		os.Exit(1)
	}
}

func run(cfgPath, resultsDir, out string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	runs, err := results.LoadRuns(resultsDir)
	if err != nil {
		return err
	}
	return plot.Render(cfg, runs, out)
}
