package results

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	StatusPass  = "pass"
	StatusFail  = "fail"
	StatusError = "error"

	maxTraceBytes = 16 * 1024
)

// NormalizedResult is the canonical per-registry JSON artifact consumed by sitegen.
type NormalizedResult struct {
	Registry RegistryInfo       `json:"registry"`
	Spec     SpecInfo           `json:"spec"`
	Run      RunInfo            `json:"run"`
	Summary  Summary            `json:"summary"`
	APIs     []CapabilityResult `json:"apis"`
	Data     []CapabilityResult `json:"data"`
	Groups   []TestGroup        `json:"groups"`
}

type RegistryInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Homepage    string `json:"homepage,omitempty"`
	Tier        string `json:"tier"`
	Version     string `json:"version,omitempty"`
	Image       string `json:"image,omitempty"`
	ImageDigest string `json:"image_digest,omitempty"`
	Notes       string `json:"notes,omitempty"`
}

type SpecInfo struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

type RunInfo struct {
	Timestamp       time.Time         `json:"timestamp"`
	DurationSeconds float64           `json:"duration_seconds"`
	Status          string            `json:"status"` // pass | fail | error
	ErrorMessage    string            `json:"error_message,omitempty"`
	TLS             string            `json:"tls,omitempty"`
	ConfigOverrides map[string]string `json:"config_overrides,omitempty"`
	HasHTMLReport   bool              `json:"has_html_report"`
	HasRawYAML      bool              `json:"has_raw_yaml"`
}

type Summary struct {
	APIs  CapabilityCounts `json:"apis"`
	Data  CapabilityCounts `json:"data"`
	Tests TestCounts       `json:"tests"`
}

type CapabilityCounts struct {
	Passed   int `json:"passed"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
	Disabled int `json:"disabled"`
	Total    int `json:"total"`
}

type TestCounts struct {
	Passed   int     `json:"passed"`
	Failed   int     `json:"failed"`
	Skipped  int     `json:"skipped"`
	Total    int     `json:"total"`
	PassRate float64 `json:"pass_rate"`
}

type CapabilityResult struct {
	Name   string `json:"name"`
	Status string `json:"status"` // Pass | Fail | Skip | Disabled
}

type TestGroup struct {
	Name    string     `json:"name"`
	Passed  int        `json:"passed"`
	Failed  int        `json:"failed"`
	Skipped int        `json:"skipped"`
	Total   int        `json:"total"`
	Cases   []TestCase `json:"cases"`
}

type TestCase struct {
	Name            string  `json:"name"`
	Status          string  `json:"status"` // passed | failed | skipped
	DurationSeconds float64 `json:"duration_seconds"`
	Message         string  `json:"message,omitempty"`
	Trace           string  `json:"trace,omitempty"`
}

// upstreamResultsYAML matches the results.yaml emitted by distribution-spec/conformance.
type upstreamResultsYAML struct {
	Config struct {
		Version string `yaml:"version"`
		Commit  string `yaml:"commit"`
		TLS     string `yaml:"tls"`
	} `yaml:"config"`
	APIs map[string]string `yaml:"apis"`
	Data map[string]string `yaml:"data"`
}

// junitTestSuites matches the junit.xml emitted by distribution-spec/conformance.
type junitTestSuites struct {
	XMLName xml.Name         `xml:"testsuites"`
	Time    float64          `xml:"time,attr"`
	Suites  []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	Name  string          `xml:"name,attr"`
	Time  float64         `xml:"time,attr"`
	Cases []junitTestCase `xml:"testcase"`
}

type junitTestCase struct {
	Name      string        `xml:"name,attr"`
	ClassName string        `xml:"classname,attr"`
	Time      float64       `xml:"time,attr"`
	Status    string        `xml:"status,attr"`
	Failure   *junitMessage `xml:"failure"`
	Error     *junitMessage `xml:"error"`
	Skipped   *junitMessage `xml:"skipped"`
	SystemOut string        `xml:"system-out"`
	SystemErr string        `xml:"system-err"`
}

type junitMessage struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

// ParseRaw parses the upstream results.yaml and junit.xml files into a NormalizedResult.
// Callers fill in Registry and Run metadata after parsing.
func ParseRaw(resultsYAMLPath, junitXMLPath string) (*NormalizedResult, error) {
	yamlBytes, err := os.ReadFile(resultsYAMLPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", resultsYAMLPath, err)
	}
	var rawYAML upstreamResultsYAML
	if err := yaml.Unmarshal(yamlBytes, &rawYAML); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", resultsYAMLPath, err)
	}

	xmlBytes, err := os.ReadFile(junitXMLPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", junitXMLPath, err)
	}
	var rawJUnit junitTestSuites
	if err := xml.Unmarshal(xmlBytes, &rawJUnit); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", junitXMLPath, err)
	}

	res := &NormalizedResult{
		Spec: SpecInfo{
			Version: rawYAML.Config.Version,
			Commit:  rawYAML.Config.Commit,
		},
		Run: RunInfo{
			DurationSeconds: rawJUnit.Time,
			TLS:             rawYAML.Config.TLS,
		},
	}

	res.APIs, res.Summary.APIs = parseCapabilities(rawYAML.APIs)
	res.Data, res.Summary.Data = parseCapabilities(rawYAML.Data)
	res.Groups, res.Summary.Tests = parseJUnit(rawJUnit)

	if res.Summary.Tests.Failed > 0 || res.Summary.APIs.Failed > 0 || res.Summary.Data.Failed > 0 {
		res.Run.Status = StatusFail
	} else {
		res.Run.Status = StatusPass
	}

	return res, nil
}

func parseCapabilities(m map[string]string) ([]CapabilityResult, CapabilityCounts) {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]CapabilityResult, 0, len(names))
	var counts CapabilityCounts
	for _, name := range names {
		status := m[name]
		out = append(out, CapabilityResult{
			Name:   name,
			Status: status,
		})
		switch strings.ToLower(status) {
		case "pass":
			counts.Passed++
			counts.Total++
		case "fail":
			counts.Failed++
			counts.Total++
		case "skip":
			counts.Skipped++
			counts.Total++
		case "disabled":
			counts.Disabled++
		default:
			counts.Total++
		}
	}
	return out, counts
}

func parseJUnit(suites junitTestSuites) ([]TestGroup, TestCounts) {
	groupOrder := make([]string, 0)
	groupMap := make(map[string]*TestGroup)
	var totals TestCounts

	for _, suite := range suites.Suites {
		for _, tc := range suite.Cases {
			groupName, caseName := splitTestName(tc.Name)
			grp, ok := groupMap[groupName]
			if !ok {
				grp = &TestGroup{Name: groupName}
				groupMap[groupName] = grp
				groupOrder = append(groupOrder, groupName)
			}

			status, msg := classifyTestCase(tc)
			item := TestCase{
				Name:            caseName,
				Status:          status,
				DurationSeconds: tc.Time,
				Message:         msg,
			}
			// Include sanitized HTTP trace for failed tests only so JSON stays lean.
			if status == "failed" && tc.SystemErr != "" {
				item.Trace = sanitizeTrace(tc.SystemErr)
			}

			grp.Cases = append(grp.Cases, item)
			grp.Total++
			totals.Total++
			switch status {
			case "passed":
				grp.Passed++
				totals.Passed++
			case "failed":
				grp.Failed++
				totals.Failed++
			case "skipped":
				grp.Skipped++
				totals.Skipped++
			}
		}
	}

	executed := totals.Passed + totals.Failed
	if executed > 0 {
		totals.PassRate = float64(totals.Passed) * 100.0 / float64(executed)
	}

	groups := make([]TestGroup, 0, len(groupOrder))
	for _, name := range groupOrder {
		groups = append(groups, *groupMap[name])
	}
	return groups, totals
}

func splitTestName(full string) (group, name string) {
	trimmed := strings.TrimPrefix(full, "OCI Conformance Test/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) == 1 {
		return parts[0], parts[0]
	}
	return parts[0], parts[1]
}

func classifyTestCase(tc junitTestCase) (status, message string) {
	sysOut := strings.TrimSpace(tc.SystemOut)
	if tc.Failure != nil {
		return "failed", firstNonEmpty(joinMessage(tc.Failure.Message, tc.Failure.Text), sysOut)
	}
	if tc.Error != nil {
		return "failed", firstNonEmpty(joinMessage(tc.Error.Message, tc.Error.Text), sysOut)
	}
	if tc.Skipped != nil {
		return "skipped", firstNonEmpty(joinMessage(tc.Skipped.Message, tc.Skipped.Text), sysOut)
	}
	switch strings.ToLower(strings.TrimSpace(tc.Status)) {
	case "fail", "failed", "failure", "error", "errored":
		return "failed", sysOut
	case "skip", "skipped":
		return "skipped", sysOut
	case "", "pass", "passed":
		return "passed", ""
	default:
		return "failed", firstNonEmpty(sysOut, fmt.Sprintf("unknown test status %q", tc.Status))
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func joinMessage(attr, body string) string {
	attr = strings.TrimSpace(attr)
	body = strings.TrimSpace(body)
	if attr != "" && body != "" && !strings.Contains(body, attr) {
		return attr + "\n" + body
	}
	if body != "" {
		return body
	}
	return attr
}

var authHeaderRe = regexp.MustCompile(`(?im)^(\s*Authorization:\s*).*$`)

func sanitizeTrace(trace string) string {
	cleaned := authHeaderRe.ReplaceAllString(trace, "${1}[REDACTED]")
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) > maxTraceBytes {
		cleaned = cleaned[:maxTraceBytes] + "\n... (truncated; see raw report.html)"
	}
	return cleaned
}

// WriteJSON writes the NormalizedResult as indented JSON.
func WriteJSON(path string, res *NormalizedResult) error {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling result: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// ReadJSON reads a NormalizedResult from disk.
func ReadJSON(path string) (*NormalizedResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var res NormalizedResult
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return &res, nil
}
