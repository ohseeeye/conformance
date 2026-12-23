package conformance

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ohseeeye/conformance/internal/config"
	"github.com/ohseeeye/conformance/internal/results"
)

const DefaultRunnerImage = "ohseeeye-conformance-runner:967efdc"

//go:embed assets/Dockerfile assets/oci-conformance.yaml
var assets embed.FS

// Options configures a single conformance run.
type Options struct {
	OutDir      string
	RunnerImage string
	PullImage   bool
	Timeout     time.Duration
	LogWriter   io.Writer
}

// Run executes the OCI conformance suite against reg and writes normalized outputs
// (latest.json, plus raw report.html and results.yaml when produced) under OutDir/<reg.ID>/.
func Run(ctx context.Context, reg *config.Registry, opts Options) (*results.NormalizedResult, error) {
	if opts.RunnerImage == "" {
		opts.RunnerImage = DefaultRunnerImage
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Minute
	}
	if opts.LogWriter == nil {
		opts.LogWriter = os.Stdout
	}
	if opts.OutDir == "" {
		opts.OutDir = "results"
	}

	absOutDir, err := filepath.Abs(filepath.Join(opts.OutDir, reg.ID))
	if err != nil {
		return nil, fmt.Errorf("resolving output dir: %w", err)
	}
	if err := os.MkdirAll(absOutDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating output dir: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "oci-conformance-"+reg.ID+"-*")
	if err != nil {
		return nil, fmt.Errorf("creating temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := writeAssets(tmpDir); err != nil {
		return nil, fmt.Errorf("writing embedded assets: %w", err)
	}

	if err := ensureRunnerImage(ctx, tmpDir, opts.RunnerImage, opts.LogWriter); err != nil {
		return nil, fmt.Errorf("preparing runner image: %w", err)
	}

	rawResultsDir := filepath.Join(tmpDir, "raw-results")
	if err := os.MkdirAll(rawResultsDir, 0o777); err != nil {
		return nil, fmt.Errorf("creating raw results dir: %w", err)
	}

	start := time.Now().UTC()
	runID := strconv.FormatInt(start.UnixNano(), 36)

	var (
		registryHost  string
		dockerNet     string
		targetCID     string
		targetHostPrt int
		imageDigest   string
		username      string
		password      string
		cleanupFns    []func()
	)
	defer func() {
		for i := len(cleanupFns) - 1; i >= 0; i-- {
			cleanupFns[i]()
		}
	}()

	switch reg.Tier {
	case config.TierSelfHosted:
		if opts.PullImage {
			fmt.Fprintf(opts.LogWriter, "==> Pulling %s\n", reg.Target.Image)
			if out, err := runCmd(ctx, "", "docker", "pull", reg.Target.Image); err != nil {
				return writeErrorResult(absOutDir, reg, "", start, fmt.Errorf("docker pull %s: %w\n%s", reg.Target.Image, err, out))
			}
		}
		imageDigest = inspectImageDigest(ctx, reg.Target.Image)

		dockerNet = fmt.Sprintf("conformance-%s-%s", reg.ID, runID)
		if out, err := runCmd(ctx, "", "docker", "network", "create", dockerNet); err != nil {
			return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("creating docker network %s: %w\n%s", dockerNet, err, out))
		}
		cleanupFns = append(cleanupFns, func() {
			rmCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = runCmd(rmCtx, "", "docker", "network", "rm", dockerNet)
		})

		for _, sc := range reg.Target.Sidecars {
			if opts.PullImage {
				fmt.Fprintf(opts.LogWriter, "==> Pulling sidecar %s (%s)\n", sc.Name, sc.Image)
				if out, err := runCmd(ctx, "", "docker", "pull", sc.Image); err != nil {
					return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("docker pull sidecar %s: %w\n%s", sc.Image, err, out))
				}
			}
			scCID, scHostPort, err := startSidecar(ctx, reg.Dir, sc, dockerNet, runID, opts.LogWriter)
			if err != nil {
				return writeErrorResult(absOutDir, reg, imageDigest, start, err)
			}
			cid := scCID
			cleanupFns = append(cleanupFns, func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_, _ = runCmd(stopCtx, "", "docker", "rm", "-f", cid)
			})
			if err := waitForSidecar(ctx, sc, cid, scHostPort, 60*time.Second, opts.LogWriter); err != nil {
				logs, _ := runCmd(context.Background(), "", "docker", "logs", "--tail", "50", cid)
				return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("sidecar %s readiness failed: %w\nlogs:\n%s", sc.Name, err, logs))
			}
		}

		if len(reg.Target.InitCmd) > 0 {
			fmt.Fprintf(opts.LogWriter, "==> Running init command for %s\n", reg.ID)
			if out, err := runInitCmd(ctx, reg, dockerNet); err != nil {
				return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("init_cmd failed: %w\n%s", err, out))
			}
		}

		targetName := fmt.Sprintf("target-%s-%s", reg.ID, runID)
		containerID, hostPort, err := startSelfHosted(ctx, reg, dockerNet, targetName, opts.LogWriter)
		if err != nil {
			return writeErrorResult(absOutDir, reg, imageDigest, start, err)
		}
		targetCID = containerID
		targetHostPrt = hostPort
		cleanupFns = append(cleanupFns, func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = runCmd(stopCtx, "", "docker", "rm", "-f", containerID)
		})

		healthURL := fmt.Sprintf("http://127.0.0.1:%d%s", hostPort, reg.Target.Healthcheck)
		fmt.Fprintf(opts.LogWriter, "==> Waiting for %s\n", healthURL)
		if err := waitForHealth(ctx, healthURL, 2*time.Minute); err != nil {
			logs, _ := runCmd(context.Background(), "", "docker", "logs", "--tail", "50", containerID)
			return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("healthcheck failed: %w\ncontainer logs:\n%s", err, logs))
		}
		registryHost = fmt.Sprintf("%s:%d", reg.ID, reg.Target.Port)

	case config.TierManaged:
		host, err := config.ExpandEnv(reg.Target.Registry)
		if err != nil {
			return writeErrorResult(absOutDir, reg, "", start, fmt.Errorf("resolving target.registry: %w", err))
		}
		registryHost = host
	}

	username = reg.Target.Username
	if reg.Target.UsernameEnv != "" {
		if v := os.Getenv(reg.Target.UsernameEnv); v != "" {
			username = v
		}
	}
	password = reg.Target.Password
	if reg.Target.PasswordEnv != "" {
		if v := os.Getenv(reg.Target.PasswordEnv); v != "" {
			password = v
		}
	}

	repo1, repo2, err := resolveRepos(reg, runID)
	if err != nil {
		return writeErrorResult(absOutDir, reg, imageDigest, start, err)
	}

	hookEnv := append(os.Environ(),
		"CONFORMANCE_ID="+reg.ID,
		"CONFORMANCE_RUN_ID="+runID,
		"CONFORMANCE_REGISTRY="+registryHost,
		"CONFORMANCE_REPO1="+repo1,
		"CONFORMANCE_REPO2="+repo2,
		"CONFORMANCE_CONTAINER_ID="+targetCID,
		"CONFORMANCE_HOST_PORT="+strconv.Itoa(targetHostPrt),
	)

	if reg.Target.SetupScript != "" {
		scriptPath, err := filepath.Abs(filepath.Join(reg.Dir, reg.Target.SetupScript))
		if err != nil {
			return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("resolving setup script: %w", err))
		}
		fmt.Fprintf(opts.LogWriter, "==> Running setup script %s\n", scriptPath)
		if out, err := runScript(ctx, reg.Dir, scriptPath, hookEnv); err != nil {
			return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("setup script failed: %w\n%s", err, out))
		}
	}
	if reg.Target.TeardownScript != "" {
		scriptPath, err := filepath.Abs(filepath.Join(reg.Dir, reg.Target.TeardownScript))
		if err != nil {
			return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("resolving teardown script: %w", err))
		}
		cleanupFns = append(cleanupFns, func() {
			tdCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			fmt.Fprintf(opts.LogWriter, "==> Running teardown script %s\n", scriptPath)
			if out, err := runScript(tdCtx, reg.Dir, scriptPath, hookEnv); err != nil {
				fmt.Fprintf(opts.LogWriter, "WARN: teardown script failed: %v\n%s\n", err, out)
			}
		})
	}

	conformanceYAML := filepath.Join(tmpDir, "oci-conformance.yaml")
	if reg.Conformance.ConfigFile != "" {
		conformanceYAML, err = filepath.Abs(filepath.Join(reg.Dir, reg.Conformance.ConfigFile))
		if err != nil {
			return writeErrorResult(absOutDir, reg, imageDigest, start, fmt.Errorf("resolving conformance.config_file: %w", err))
		}
	}

	dockerArgs := []string{
		"run", "--rm",
		"-v", conformanceYAML + ":/work/oci-conformance.yaml:ro",
		"-v", rawResultsDir + ":/results",
		"-e", "OCI_REGISTRY=" + registryHost,
		"-e", "OCI_TLS=" + reg.Target.TLS,
		"-e", "OCI_REPO1=" + repo1,
		"-e", "OCI_REPO2=" + repo2,
	}
	if dockerNet != "" {
		dockerArgs = append(dockerArgs, "--network", dockerNet)
	}
	if username != "" {
		dockerArgs = append(dockerArgs, "-e", "OCI_USERNAME="+username)
	}
	if password != "" {
		dockerArgs = append(dockerArgs, "-e", "OCI_PASSWORD="+password)
	}

	// Apply explicit conformance env overrides in deterministic order.
	overrideKeys := make([]string, 0, len(reg.Conformance.Env))
	for k := range reg.Conformance.Env {
		overrideKeys = append(overrideKeys, k)
	}
	sort.Strings(overrideKeys)
	recordedOverrides := make(map[string]string)
	for _, k := range overrideKeys {
		v := reg.Conformance.Env[k]
		dockerArgs = append(dockerArgs, "-e", k+"="+v)
		if !isSecretEnv(k) {
			recordedOverrides[k] = v
		}
	}

	if currentUser, err := user.Current(); err == nil && currentUser.Uid != "" && currentUser.Gid != "" {
		dockerArgs = append(dockerArgs, "--user", currentUser.Uid+":"+currentUser.Gid)
	}
	dockerArgs = append(dockerArgs, opts.RunnerImage)

	fmt.Fprintf(opts.LogWriter, "==> Running OCI conformance suite against %s (%s)\n", reg.ID, registryHost)
	runCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	runOut, runErr := runCmd(runCtx, tmpDir, "docker", dockerArgs...)
	if runOut != "" {
		fmt.Fprintln(opts.LogWriter, runOut)
	}

	rawYAMLPath := filepath.Join(rawResultsDir, "results.yaml")
	rawJUnitPath := filepath.Join(rawResultsDir, "junit.xml")
	rawHTMLPath := filepath.Join(rawResultsDir, "report.html")

	parsed, parseErr := results.ParseRaw(rawYAMLPath, rawJUnitPath)
	if parseErr != nil {
		tail := strings.TrimSpace(runOut)
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		msg := fmt.Errorf("conformance run produced no parseable results (run err: %v; parse err: %w)\nrunner output tail:\n%s", runErr, parseErr, tail)
		return writeErrorResult(absOutDir, reg, imageDigest, start, msg)
	}

	parsed.Registry = results.RegistryInfo{
		ID:          reg.ID,
		Name:        reg.Name,
		Homepage:    reg.Homepage,
		Tier:        reg.Tier,
		Version:     reg.Version,
		Image:       reg.Target.Image,
		ImageDigest: imageDigest,
		Notes:       reg.Notes,
	}
	parsed.Run.Timestamp = start
	if parsed.Run.DurationSeconds == 0 {
		parsed.Run.DurationSeconds = time.Since(start).Seconds()
	}
	if len(recordedOverrides) > 0 {
		parsed.Run.ConfigOverrides = recordedOverrides
	}

	// Copy raw upstream artifacts alongside latest.json for full auditability.
	if err := copyFile(rawHTMLPath, filepath.Join(absOutDir, "report.html")); err == nil {
		parsed.Run.HasHTMLReport = true
	}
	if err := copyFile(rawYAMLPath, filepath.Join(absOutDir, "results.yaml")); err == nil {
		parsed.Run.HasRawYAML = true
	}

	if err := results.WriteJSON(filepath.Join(absOutDir, "latest.json"), parsed); err != nil {
		return nil, err
	}

	return parsed, nil
}

func writeErrorResult(outDir string, reg *config.Registry, imageDigest string, start time.Time, runErr error) (*results.NormalizedResult, error) {
	res := &results.NormalizedResult{
		Registry: results.RegistryInfo{
			ID:          reg.ID,
			Name:        reg.Name,
			Homepage:    reg.Homepage,
			Tier:        reg.Tier,
			Version:     reg.Version,
			Image:       reg.Target.Image,
			ImageDigest: imageDigest,
			Notes:       reg.Notes,
		},
		Run: results.RunInfo{
			Timestamp:       start,
			DurationSeconds: time.Since(start).Seconds(),
			Status:          results.StatusError,
			ErrorMessage:    runErr.Error(),
			TLS:             reg.Target.TLS,
		},
	}
	if err := results.WriteJSON(filepath.Join(outDir, "latest.json"), res); err != nil {
		return nil, err
	}
	return res, runErr
}

func resolveRepos(reg *config.Registry, runID string) (string, string, error) {
	repo1 := reg.Target.Repo1
	if repo1 == "" {
		repo1 = fmt.Sprintf("conformance/%s/%s/repo1", reg.ID, runID)
	} else {
		var err error
		repo1, err = config.ExpandEnv(strings.ReplaceAll(repo1, "{run_id}", runID))
		if err != nil {
			return "", "", fmt.Errorf("resolving target.repo1: %w", err)
		}
	}

	repo2 := reg.Target.Repo2
	if repo2 == "" {
		repo2 = fmt.Sprintf("conformance/%s/%s/repo2", reg.ID, runID)
	} else {
		var err error
		repo2, err = config.ExpandEnv(strings.ReplaceAll(repo2, "{run_id}", runID))
		if err != nil {
			return "", "", fmt.Errorf("resolving target.repo2: %w", err)
		}
	}
	return repo1, repo2, nil
}

func startSidecar(ctx context.Context, baseDir string, sc config.SidecarConfig, networkName, runID string, logw io.Writer) (containerID string, hostPort int, err error) {
	containerName := fmt.Sprintf("sidecar-%s-%s", sc.Name, runID)
	args := []string{
		"run", "-d",
		"--name", containerName,
		"--network", networkName,
		"--network-alias", sc.Name,
	}
	if sc.Port > 0 && len(sc.ReadyCmd) == 0 {
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:0:%d", sc.Port))
	}
	args = appendEnvAndMounts(args, baseDir, sc.Env, sc.Mounts)
	args = append(args, sc.Image)
	args = append(args, sc.Args...)

	fmt.Fprintf(logw, "==> Starting sidecar %s (%s)\n", sc.Name, sc.Image)
	out, err := runCmd(ctx, baseDir, "docker", args...)
	if err != nil {
		return "", 0, fmt.Errorf("starting sidecar %s: %w\n%s", sc.Name, err, out)
	}
	containerID = strings.TrimSpace(out)

	if sc.Port > 0 && len(sc.ReadyCmd) == 0 {
		portOut, err := runCmd(ctx, "", "docker", "port", containerID, fmt.Sprintf("%d/tcp", sc.Port))
		if err != nil {
			_, _ = runCmd(context.Background(), "", "docker", "rm", "-f", containerID)
			return "", 0, fmt.Errorf("inspecting sidecar %s port: %w\n%s", sc.Name, err, portOut)
		}
		firstLine := strings.TrimSpace(strings.Split(strings.TrimSpace(portOut), "\n")[0])
		if idx := strings.LastIndex(firstLine, ":"); idx >= 0 {
			hostPort, err = strconv.Atoi(firstLine[idx+1:])
			if err != nil {
				_, _ = runCmd(context.Background(), "", "docker", "rm", "-f", containerID)
				return "", 0, fmt.Errorf("parsing sidecar %s port: %w", sc.Name, err)
			}
		}
	}
	return containerID, hostPort, nil
}

func waitForSidecar(ctx context.Context, sc config.SidecarConfig, containerID string, hostPort int, timeout time.Duration, logw io.Writer) error {
	if len(sc.ReadyCmd) == 0 && hostPort == 0 {
		return nil
	}
	fmt.Fprintf(logw, "==> Waiting for sidecar %s\n", sc.Name)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if len(sc.ReadyCmd) > 0 {
			execArgs := append([]string{"exec", containerID}, sc.ReadyCmd...)
			out, err := runCmd(ctx, "", "docker", execArgs...)
			if err == nil {
				return nil
			}
			lastErr = fmt.Errorf("%v: %s", err, strings.TrimSpace(out))
		} else {
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", hostPort), 2*time.Second)
			if err == nil {
				conn.Close()
				return nil
			}
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for sidecar %s: %v", sc.Name, lastErr)
}

func runInitCmd(ctx context.Context, reg *config.Registry, networkName string) (string, error) {
	args := []string{
		"run", "--rm",
		"--entrypoint", "",
		"--network", networkName,
	}
	args = appendEnvAndMounts(args, reg.Dir, reg.Target.Env, reg.Target.Mounts)
	args = append(args, reg.Target.Image)
	args = append(args, reg.Target.InitCmd...)
	return runCmd(ctx, reg.Dir, "docker", args...)
}

func appendEnvAndMounts(args []string, baseDir string, env map[string]string, mounts []string) []string {
	envKeys := make([]string, 0, len(env))
	for k := range env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		args = append(args, "-e", k+"="+env[k])
	}
	for _, m := range mounts {
		parts := strings.Split(m, ":")
		if len(parts) < 2 {
			continue
		}
		src := parts[0]
		if !filepath.IsAbs(src) {
			if abs, err := filepath.Abs(filepath.Join(baseDir, src)); err == nil {
				src = abs
			}
		}
		parts[0] = src
		args = append(args, "-v", strings.Join(parts, ":"))
	}
	return args
}

func startSelfHosted(ctx context.Context, reg *config.Registry, networkName, containerName string, logw io.Writer) (containerID string, hostPort int, err error) {
	publishPort := reg.Target.HealthcheckPort
	if publishPort <= 0 {
		publishPort = reg.Target.Port
	}
	args := []string{
		"run", "-d",
		"--name", containerName,
		"--network", networkName,
		"--network-alias", reg.ID,
		"-p", fmt.Sprintf("127.0.0.1:0:%d", publishPort),
	}

	envKeys := make([]string, 0, len(reg.Target.Env))
	for k := range reg.Target.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		args = append(args, "-e", k+"="+reg.Target.Env[k])
	}

	for _, m := range reg.Target.Mounts {
		parts := strings.Split(m, ":")
		if len(parts) < 2 {
			return "", 0, fmt.Errorf("invalid mount %q", m)
		}
		src := parts[0]
		if !filepath.IsAbs(src) {
			src, err = filepath.Abs(filepath.Join(reg.Dir, src))
			if err != nil {
				return "", 0, fmt.Errorf("resolving mount %q: %w", m, err)
			}
		}
		parts[0] = src
		args = append(args, "-v", strings.Join(parts, ":"))
	}

	args = append(args, reg.Target.Image)
	args = append(args, reg.Target.Args...)

	fmt.Fprintf(logw, "==> Starting container %s\n", reg.Target.Image)
	out, err := runCmd(ctx, reg.Dir, "docker", args...)
	if err != nil {
		return "", 0, fmt.Errorf("starting target container: %w\n%s", err, out)
	}
	containerID = strings.TrimSpace(out)

	portOut, err := runCmd(ctx, "", "docker", "port", containerID, fmt.Sprintf("%d/tcp", publishPort))
	if err != nil {
		_, _ = runCmd(context.Background(), "", "docker", "rm", "-f", containerID)
		return "", 0, fmt.Errorf("inspecting mapped port: %w\n%s", err, portOut)
	}
	// Output format: "127.0.0.1:54321"
	firstLine := strings.TrimSpace(strings.Split(strings.TrimSpace(portOut), "\n")[0])
	idx := strings.LastIndex(firstLine, ":")
	if idx < 0 {
		_, _ = runCmd(context.Background(), "", "docker", "rm", "-f", containerID)
		return "", 0, fmt.Errorf("unexpected docker port output: %q", portOut)
	}
	hostPort, err = strconv.Atoi(firstLine[idx+1:])
	if err != nil {
		_, _ = runCmd(context.Background(), "", "docker", "rm", "-f", containerID)
		return "", 0, fmt.Errorf("parsing mapped port from %q: %w", portOut, err)
	}
	return containerID, hostPort, nil
}

func inspectImageDigest(ctx context.Context, image string) string {
	out, err := runCmd(ctx, "", "docker", "image", "inspect", "--format", "{{index .RepoDigests 0}}", image)
	if err != nil {
		return ""
	}
	digest := strings.TrimSpace(out)
	if idx := strings.Index(digest, "@"); idx >= 0 {
		return digest[idx+1:]
	}
	return digest
}

func waitForHealth(ctx context.Context, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 3 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for %s: %v", url, lastErr)
}

func ensureRunnerImage(ctx context.Context, assetsDir, image string, logw io.Writer) error {
	if _, err := runCmd(ctx, "", "docker", "image", "inspect", image); err == nil {
		return nil
	}
	fmt.Fprintf(logw, "==> Building pinned conformance runner image %s\n", image)
	out, err := runCmd(ctx, assetsDir, "docker", "build", "-t", image, ".")
	if err != nil {
		return fmt.Errorf("docker build failed: %w\n%s", err, out)
	}
	return nil
}

func writeAssets(dir string) error {
	for _, name := range []string{"Dockerfile", "oci-conformance.yaml"} {
		data, err := assets.ReadFile("assets/" + name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func runCmd(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func runScript(ctx context.Context, dir, scriptPath string, env []string) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", scriptPath)
	cmd.Dir = dir
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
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

func isSecretEnv(k string) bool {
	upper := strings.ToUpper(k)
	return strings.Contains(upper, "PASS") ||
		strings.Contains(upper, "SECRET") ||
		strings.Contains(upper, "TOKEN") ||
		strings.Contains(upper, "KEY")
}
