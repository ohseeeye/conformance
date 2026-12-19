package results

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRaw(t *testing.T) {
	dir := t.TempDir()

	yamlContent := `config:
  tls: disabled
  version: "1.1"
  commit: 967efdc079b91785ad18c77cc4f8991a47feefbf
apis:
  Ping: Pass
  Referrers: Fail
  Blob anonymous mount: Skip
data:
  Image: Pass
  Sparse Manifests: Disabled
`
	junitContent := `<testsuites time="2.50" tests="4" skipped="1">
  <testsuite name="OCI Conformance Test" tests="4" failures="1" errors="0" skipped="1" time="2.50">
    <testcase name="OCI Conformance Test/ping" time="0.01" status="passed"></testcase>
    <testcase name="OCI Conformance Test/sha256 blobs/get" time="0.02" status="passed"></testcase>
    <testcase name="OCI Conformance Test/referrers/list" time="0.10" status="failed">
      <failure message="expected 200, got 404">status mismatch</failure>
      <system-err>~~~ REQUEST ~~~
Method: GET
Authorization: Bearer super-secret-token-123
~~~ RESPONSE ~~~
Status: 404</system-err>
    </testcase>
    <testcase name="OCI Conformance Test/sha256 blobs/anon-mount" time="0.00" status="skipped">
      <skipped message="anonymous mount skipped"/>
    </testcase>
  </testsuite>
</testsuites>
`
	yamlPath := filepath.Join(dir, "results.yaml")
	junitPath := filepath.Join(dir, "junit.xml")
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(junitPath, []byte(junitContent), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := ParseRaw(yamlPath, junitPath)
	if err != nil {
		t.Fatalf("ParseRaw failed: %v", err)
	}

	if res.Run.Status != StatusFail {
		t.Fatalf("status = %q, want %q", res.Run.Status, StatusFail)
	}
	if res.Spec.Version != "1.1" || res.Spec.Commit != "967efdc079b91785ad18c77cc4f8991a47feefbf" {
		t.Fatalf("unexpected spec: %+v", res.Spec)
	}
	if res.Summary.APIs.Passed != 1 || res.Summary.APIs.Failed != 1 || res.Summary.APIs.Skipped != 1 || res.Summary.APIs.Total != 3 {
		t.Fatalf("unexpected API counts: %+v", res.Summary.APIs)
	}
	if res.Summary.Data.Passed != 1 || res.Summary.Data.Disabled != 1 || res.Summary.Data.Total != 1 {
		t.Fatalf("unexpected Data counts: %+v", res.Summary.Data)
	}
	if res.Summary.Tests.Passed != 2 || res.Summary.Tests.Failed != 1 || res.Summary.Tests.Skipped != 1 || res.Summary.Tests.Total != 4 {
		t.Fatalf("unexpected Test counts: %+v", res.Summary.Tests)
	}
	if len(res.Groups) != 3 {
		t.Fatalf("expected 3 groups, got %d", len(res.Groups))
	}

	// Verify Authorization header is redacted in failed trace.
	var foundFailed bool
	for _, g := range res.Groups {
		for _, c := range g.Cases {
			if c.Status == "failed" {
				foundFailed = true
				if strings.Contains(c.Trace, "super-secret-token-123") {
					t.Fatalf("trace leaked secret token: %s", c.Trace)
				}
				if !strings.Contains(c.Trace, "[REDACTED]") {
					t.Fatalf("expected redacted header in trace: %s", c.Trace)
				}
			}
		}
	}
	if !foundFailed {
		t.Fatal("expected to find failed test case")
	}
}

func TestClassifyStatusAttributeOnly(t *testing.T) {
	status, msg := classifyTestCase(junitTestCase{
		Name:      "OCI Conformance Test/ping",
		Status:    "FAIL",
		SystemOut: "connection refused",
	})
	if status != "failed" || msg != "connection refused" {
		t.Fatalf("got (%q, %q), want (\"failed\", \"connection refused\")", status, msg)
	}

	status, msg = classifyTestCase(junitTestCase{
		Name:      "OCI Conformance Test/anon",
		Status:    "skipped",
		SystemOut: "fell back to POST+PUT",
	})
	if status != "skipped" || msg != "fell back to POST+PUT" {
		t.Fatalf("got (%q, %q), want (\"skipped\", \"fell back to POST+PUT\")", status, msg)
	}
}
