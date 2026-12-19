package sitegen

import (
	"embed"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ohseeeye/conformance/internal/config"
	"github.com/ohseeeye/conformance/internal/results"
)

//go:embed templates/index.html templates/detail.html templates/style.css
var templateFS embed.FS

// Options controls static site generation.
type Options struct {
	ResultsDir string
	OutDir     string
	CNAME      string
}

type indexData struct {
	SpecVersion string
	SpecCommit  string
	GeneratedAt time.Time
	SelfHosted  []*results.NormalizedResult
	Managed     []*results.NormalizedResult
}

// Generate reads all results/<id>/latest.json files from opts.ResultsDir and writes
// the static site to opts.OutDir.
func Generate(opts Options) error {
	if opts.ResultsDir == "" {
		opts.ResultsDir = "results"
	}
	if opts.OutDir == "" {
		opts.OutDir = "site"
	}

	all, err := loadResults(opts.ResultsDir)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return fmt.Errorf("creating site out dir: %w", err)
	}

	css, err := templateFS.ReadFile("templates/style.css")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "style.css"), css, 0o644); err != nil {
		return fmt.Errorf("writing style.css: %w", err)
	}

	if opts.CNAME != "" {
		if err := os.WriteFile(filepath.Join(opts.OutDir, "CNAME"), []byte(strings.TrimSpace(opts.CNAME)+"\n"), 0o644); err != nil {
			return fmt.Errorf("writing CNAME: %w", err)
		}
	}

	funcs := templateFuncs()
	indexTmpl, err := template.New("index.html").Funcs(funcs).ParseFS(templateFS, "templates/index.html")
	if err != nil {
		return fmt.Errorf("parsing index template: %w", err)
	}
	detailTmpl, err := template.New("detail.html").Funcs(funcs).ParseFS(templateFS, "templates/detail.html")
	if err != nil {
		return fmt.Errorf("parsing detail template: %w", err)
	}

	var data indexData
	for _, r := range all {
		if r.Spec.Version != "" && data.SpecVersion == "" {
			data.SpecVersion = r.Spec.Version
			data.SpecCommit = r.Spec.Commit
		}
		if r.Run.Timestamp.After(data.GeneratedAt) {
			data.GeneratedAt = r.Run.Timestamp
		}
		if r.Registry.Tier == config.TierManaged {
			data.Managed = append(data.Managed, r)
		} else {
			data.SelfHosted = append(data.SelfHosted, r)
		}
	}
	if data.GeneratedAt.IsZero() {
		data.GeneratedAt = time.Now().UTC()
	}

	sortResults(data.SelfHosted)
	sortResults(data.Managed)

	if err := renderToFile(indexTmpl, filepath.Join(opts.OutDir, "index.html"), data); err != nil {
		return err
	}

	for _, r := range all {
		regOutDir := filepath.Join(opts.OutDir, "registries", r.Registry.ID)
		if err := os.MkdirAll(regOutDir, 0o755); err != nil {
			return fmt.Errorf("creating dir for %s: %w", r.Registry.ID, err)
		}
		if err := renderToFile(detailTmpl, filepath.Join(regOutDir, "index.html"), r); err != nil {
			return err
		}
		// Copy raw files alongside the detail page so relative links work.
		srcDir := filepath.Join(opts.ResultsDir, r.Registry.ID)
		for _, fname := range []string{"latest.json", "results.yaml", "report.html"} {
			src := filepath.Join(srcDir, fname)
			if _, err := os.Stat(src); err == nil {
				if err := copyFile(src, filepath.Join(regOutDir, fname)); err != nil {
					return fmt.Errorf("copying %s for %s: %w", fname, r.Registry.ID, err)
				}
			}
		}
	}

	return nil
}

func loadResults(dir string) ([]*results.NormalizedResult, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading results dir %s: %w", dir, err)
	}
	var out []*results.NormalizedResult
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name(), "latest.json")
		if _, err := os.Stat(p); os.IsNotExist(err) {
			continue
		}
		res, err := results.ReadJSON(p)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

func sortResults(items []*results.NormalizedResult) {
	sort.Slice(items, func(i, j int) bool {
		// Sort by pass rate descending, then name ascending.
		aErr := items[i].Run.Status == results.StatusError
		bErr := items[j].Run.Status == results.StatusError
		if aErr != bErr {
			return !aErr
		}
		if items[i].Summary.Tests.PassRate != items[j].Summary.Tests.PassRate {
			return items[i].Summary.Tests.PassRate > items[j].Summary.Tests.PassRate
		}
		return strings.ToLower(items[i].Registry.Name) < strings.ToLower(items[j].Registry.Name)
	})
}

func renderToFile(tmpl *template.Template, path string, data any) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	defer f.Close()
	if err := tmpl.Execute(f, data); err != nil {
		return fmt.Errorf("rendering %s: %w", path, err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"dict": func(kv ...any) map[string]any {
			m := make(map[string]any, len(kv)/2)
			for i := 0; i+1 < len(kv); i += 2 {
				if k, ok := kv[i].(string); ok {
					m[k] = kv[i+1]
				}
			}
			return m
		},
		"upper": strings.ToUpper,
		"shortSHA": func(s string) string {
			if len(s) > 7 {
				return s[:7]
			}
			return s
		},
		"shortDigest": func(s string) string {
			if len(s) > 19 {
				return s[:19] + "…"
			}
			return s
		},
		"formatDate": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.UTC().Format("Jan 02")
		},
		"formatDuration": func(sec float64) string {
			if sec < 0.001 {
				return "<1ms"
			}
			if sec < 1.0 {
				return fmt.Sprintf("%.0fms", sec*1000)
			}
			return fmt.Sprintf("%.2fs", sec)
		},
		"tierLabel": func(tier string) string {
			if tier == config.TierManaged {
				return "Hosted / Commercial"
			}
			return "Self-Hosted"
		},
		"capPillClass": func(c results.CapabilityCounts) string {
			if c.Failed > 0 {
				return "pill-fail"
			}
			if c.Passed == 0 {
				return "pill-muted"
			}
			return "pill-pass"
		},
		"testPillClass": func(c results.TestCounts) string {
			if c.Failed > 0 {
				return "pill-fail"
			}
			if c.Passed == 0 {
				return "pill-muted"
			}
			return "pill-pass"
		},
		"statusPillClass": func(s string) string {
			switch strings.ToLower(s) {
			case "pass", "passed":
				return "pill-pass"
			case "fail", "failed":
				return "pill-fail"
			case "skip", "skipped":
				return "pill-skip"
			default:
				return "pill-muted"
			}
		},
	}
}
