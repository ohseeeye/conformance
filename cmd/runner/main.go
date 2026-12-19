package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ohseeeye/conformance/internal/conformance"
	"github.com/ohseeeye/conformance/internal/config"
	"github.com/ohseeeye/conformance/internal/results"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "list":
		err = cmdList(os.Args[2:])
	case "validate":
		err = cmdValidate(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `Usage: runner <command> [flags]

Commands:
  run <id>    Run OCI conformance tests against a registry definition
  list        List configured registries (supports --tier and --json)
  validate    Validate all registries/*/registry.yaml definitions
`)
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	registriesDir := fs.String("registries", "registries", "Directory containing registry definitions")
	outDir := fs.String("out", "results", "Output directory for normalized results")
	pull := fs.Bool("pull", true, "Pull self-hosted container image before running")
	timeout := fs.Duration("timeout", 15*time.Minute, "Timeout for conformance execution")
	runnerImage := fs.String("runner-image", conformance.DefaultRunnerImage, "Conformance runner Docker image tag")
	failOnTestFailure := fs.Bool("fail-on-test-failure", false, "Exit non-zero when conformance tests fail")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("expected exactly one registry id, got %d", fs.NArg())
	}
	id := fs.Arg(0)

	cfgPath := filepath.Join(*registriesDir, id, "registry.yaml")
	reg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}

	res, err := conformance.Run(ctx, reg, conformance.Options{
		OutDir:      *outDir,
		RunnerImage: *runnerImage,
		PullImage:   *pull,
		Timeout:     *timeout,
		LogWriter:   os.Stdout,
	})
	if err != nil {
		return err
	}

	fmt.Printf("==> %s: status=%s apis=%d/%d data=%d/%d tests=%d/%d (%.1f%%)\n",
		res.Registry.ID,
		res.Run.Status,
		res.Summary.APIs.Passed, res.Summary.APIs.Total,
		res.Summary.Data.Passed, res.Summary.Data.Total,
		res.Summary.Tests.Passed, res.Summary.Tests.Total,
		res.Summary.Tests.PassRate,
	)

	if *failOnTestFailure && res.Run.Status != results.StatusPass {
		return fmt.Errorf("conformance tests failed for %s", id)
	}
	return nil
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	registriesDir := fs.String("registries", "registries", "Directory containing registry definitions")
	tier := fs.String("tier", "", "Filter by tier (self-hosted or managed)")
	asJSON := fs.Bool("json", false, "Emit JSON array of registry IDs (for CI matrices)")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}

	regs, err := config.LoadAll(*registriesDir)
	if err != nil {
		return err
	}

	var filtered []*config.Registry
	for _, r := range regs {
		if *tier != "" && r.Tier != *tier {
			continue
		}
		filtered = append(filtered, r)
	}

	if *asJSON {
		ids := make([]string, 0, len(filtered))
		for _, r := range filtered {
			ids = append(ids, r.ID)
		}
		enc := json.NewEncoder(os.Stdout)
		return enc.Encode(ids)
	}

	for _, r := range filtered {
		fmt.Printf("%-24s %-12s %s\n", r.ID, r.Tier, r.Name)
	}
	return nil
}

func cmdValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	registriesDir := fs.String("registries", "registries", "Directory containing registry definitions")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}

	regs, err := config.LoadAll(*registriesDir)
	if err != nil {
		return err
	}
	fmt.Printf("Validated %d registry definition(s).\n", len(regs))
	return nil
}

// reorderFlags moves flag arguments before positional arguments so callers can
// write either `runner run --out results zot` or `runner run zot --out results`.
func reorderFlags(args []string) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(arg) > 1 && arg[0] == '-' {
			flags = append(flags, arg)
			// If it's a value flag without '=' (and not a known bool flag), consume next arg too.
			if !containsEquals(arg) && !isBoolFlag(arg) && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			positional = append(positional, arg)
		}
	}
	return append(flags, positional...)
}

func containsEquals(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '=' {
			return true
		}
	}
	return false
}

func isBoolFlag(arg string) bool {
	switch arg {
	case "-pull", "--pull", "-fail-on-test-failure", "--fail-on-test-failure", "-json", "--json":
		return true
	default:
		return false
	}
}
