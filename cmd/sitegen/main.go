package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/ohseeeye/conformance/internal/sitegen"
)

func main() {
	resultsDir := flag.String("results", "results", "Directory containing per-registry latest.json results")
	outDir := flag.String("out", "site", "Output directory for generated static site")
	cname := flag.String("cname", "conformance.ohseeeye.com", "Custom domain for GitHub Pages CNAME (empty to omit)")
	flag.Parse()

	if err := sitegen.Generate(sitegen.Options{
		ResultsDir: *resultsDir,
		OutDir:     *outDir,
		CNAME:      *cname,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Generated static site in %s\n", *outDir)
}
