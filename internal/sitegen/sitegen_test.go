package sitegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohseeeye/conformance/internal/config"
	"github.com/ohseeeye/conformance/internal/results"
)

func TestGenerateSite(t *testing.T) {
	resultsDir := t.TempDir()
	outDir := t.TempDir()

	sample := []*results.NormalizedResult{
		{
			Registry: results.RegistryInfo{
				ID:       "cairn-sqlite",
				Name:     "Cairn (SQLite)",
				Homepage: "https://github.com/ohseeeye/registry",
				Tier:     config.TierSelfHosted,
				Version:  "sqlite",
				Image:    "ohseeeye/registry:sqlite",
			},
			Spec: results.SpecInfo{
				Version: "1.1",
				Commit:  "967efdc079b91785ad18c77cc4f8991a47feefbf",
			},
			Run: results.RunInfo{
				Timestamp:       time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
				DurationSeconds: 3.4,
				Status:          results.StatusPass,
				TLS:             "disabled",
			},
			Summary: results.Summary{
				APIs:  results.CapabilityCounts{Passed: 27, Skipped: 1, Total: 28},
				Data:  results.CapabilityCounts{Passed: 23, Disabled: 1, Total: 23},
				Tests: results.TestCounts{Passed: 980, Skipped: 2, Total: 982, PassRate: 100.0},
			},
			APIs: []results.CapabilityResult{{Name: "Ping", Status: "Pass"}},
			Data: []results.CapabilityResult{{Name: "Image", Status: "Pass"}},
			Groups: []results.TestGroup{
				{
					Name:   "ping",
					Passed: 1,
					Total:  1,
					Cases:  []results.TestCase{{Name: "ping", Status: "passed", DurationSeconds: 0.001}},
				},
			},
		},
		{
			Registry: results.RegistryInfo{
				ID:   "ghcr",
				Name: "GitHub Container Registry",
				Tier: config.TierManaged,
			},
			Spec: results.SpecInfo{Version: "1.1", Commit: "967efdc079b91785ad18c77cc4f8991a47feefbf"},
			Run: results.RunInfo{
				Timestamp:       time.Date(2026, 12, 19, 10, 5, 0, 0, time.UTC),
				DurationSeconds: 18.2,
				Status:          results.StatusFail,
				TLS:             "enabled",
			},
			Summary: results.Summary{
				APIs:  results.CapabilityCounts{Passed: 24, Failed: 2, Skipped: 2, Total: 28},
				Data:  results.CapabilityCounts{Passed: 21, Failed: 2, Total: 23},
				Tests: results.TestCounts{Passed: 900, Failed: 10, Skipped: 2, Total: 912, PassRate: 98.9},
			},
			Groups: []results.TestGroup{
				{
					Name:   "referrers",
					Failed: 1,
					Total:  1,
					Cases: []results.TestCase{
						{Name: "list", Status: "failed", DurationSeconds: 0.12, Message: "expected 200, got 404"},
					},
				},
			},
		},
	}

	for _, r := range sample {
		dir := filepath.Join(resultsDir, r.Registry.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := results.WriteJSON(filepath.Join(dir, "latest.json"), r); err != nil {
			t.Fatal(err)
		}
	}

	err := Generate(Options{
		ResultsDir: resultsDir,
		OutDir:     outDir,
		CNAME:      "conformance.ohseeeye.com",
	})
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	indexHTML, err := os.ReadFile(filepath.Join(outDir, "index.html"))
	if err != nil {
		t.Fatalf("reading index.html: %v", err)
	}
	for _, want := range []string{"Cairn (SQLite)", "GitHub Container Registry", "Self-Hosted / Open Source", "Hosted / Commercial"} {
		if !strings.Contains(string(indexHTML), want) {
			t.Errorf("index.html missing %q", want)
		}
	}

	detailHTML, err := os.ReadFile(filepath.Join(outDir, "registries", "ghcr", "index.html"))
	if err != nil {
		t.Fatalf("reading ghcr detail page: %v", err)
	}
	if !strings.Contains(string(detailHTML), "expected 200, got 404") {
		t.Errorf("ghcr detail page missing failure message")
	}

	cname, err := os.ReadFile(filepath.Join(outDir, "CNAME"))
	if err != nil {
		t.Fatalf("reading CNAME: %v", err)
	}
	if strings.TrimSpace(string(cname)) != "conformance.ohseeeye.com" {
		t.Errorf("unexpected CNAME %q", string(cname))
	}
}
