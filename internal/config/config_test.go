package config

import (
	"path/filepath"
	"testing"
)

func TestLoadAllStarterRegistries(t *testing.T) {
	regs, err := LoadAll(filepath.Join("..", "..", "registries"))
	if err != nil {
		t.Fatalf("LoadAll failed: %v", err)
	}
	if len(regs) < 6 {
		t.Fatalf("expected at least 6 starter registries, got %d", len(regs))
	}

	var selfHosted, managed int
	for _, r := range regs {
		switch r.Tier {
		case TierSelfHosted:
			selfHosted++
		case TierManaged:
			managed++
		}
	}
	if selfHosted == 0 || managed == 0 {
		t.Fatalf("expected both self-hosted (%d) and managed (%d) registries", selfHosted, managed)
	}
}

func TestExpandEnv(t *testing.T) {
	t.Setenv("TEST_REG_HOST", "ghcr.io")
	got, err := ExpandEnv("${TEST_REG_HOST}/org/repo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ghcr.io/org/repo" {
		t.Fatalf("got %q, want %q", got, "ghcr.io/org/repo")
	}

	if _, err := ExpandEnv("${DEFINITELY_UNSET_CONFORMANCE_VAR}/repo"); err == nil {
		t.Fatal("expected error for unset env var, got nil")
	}
}
