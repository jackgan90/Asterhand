package devtool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// JobProbeResult describes the current process's Windows Job Object containment and limits.
type JobProbeResult struct {
	InJob             bool   `json:"in_job"`
	QueryOK           bool   `json:"query_ok"`
	LimitFlags        uint32 `json:"limit_flags"`
	KillOnClose       bool   `json:"kill_on_close"`
	BreakawayOK       bool   `json:"breakaway_ok"`
	SilentBreakawayOK bool   `json:"silent_breakaway_ok"`
	KillOnCloseRisk   bool   `json:"kill_on_close_risk"`
	PIDInCurrentJob   string `json:"pid_in_current_job"`
}

// DesktopShellResult is the JSON payload returned by launch desktop-shell.
type DesktopShellResult struct {
	Available bool `json:"available"`
}

// LaunchModePlan is the decision returned by ResolveLaunchMode.
type LaunchModePlan struct {
	Mode    string `json:"mode"`
	Reason  string `json:"reason"`
	Warning string `json:"warning"`
}

// VerifiedLauncherTarget describes a validated AsterhandLauncher.exe target for detached launch.
type VerifiedLauncherTarget struct {
	InstallDir string `json:"install_dir"`
	Launcher   string `json:"launcher"`
	Arguments  string `json:"arguments"`
}

// ProcessInfo captures live Windows process identity read from an open process handle.
type ProcessInfo struct {
	Running    bool
	PID        int
	Created    int64
	Executable string
}

// RunningNodeContext holds verified identity and authenticated HTTP session for a running node.
type RunningNodeContext struct {
	PID        int
	Created    int64
	Origin     string
	Executable string
	CSRF       string
	Client     *http.Client
}

// StartOptions configures StartInstalledNode.
type StartOptions struct {
	InstallDir           string
	ExpectedSourceDigest string
	LaunchMode           string
	AutoSelected         bool
	NoBrowser            bool
	CallerPID            int
	CallerInJob          bool
	CallerInJobKnown     bool
	Timeout              time.Duration
	PollInterval         time.Duration
	EarlyLogGrace        time.Duration

	// Optional hooks for unit testing without launching real OS processes or Explorer COM.
	DetachedLaunchFn func(launcher, args, installDir string) error
	DirectLaunchFn   func(installDir string, noBrowser bool) error
	ProbeRunningFn   func(dataDir, installDir, expectedExe string) (*RunningNodeContext, error)
	JobCheckFn       func(pid int) string
	DesktopEntryFn   func(callerPID int) bool
	SelfInJobFn      func() bool
	CallerInJobFn    func(pid int) bool
	LaunchAliveFn    func(dataDir string) bool
}

// StartResult is the JSON payload returned by launch start.
type StartResult struct {
	Started      bool   `json:"started"`
	Mode         string `json:"mode"`
	PID          int    `json:"pid"`
	Origin       string `json:"origin"`
	Executable   string `json:"executable"`
	SourceSHA256 string `json:"source_sha256"`
	JobCheck     string `json:"job_check,omitempty"`
	Warning      string `json:"warning,omitempty"`
}

// HasKillOnCloseRisk reports whether direct launch from this process is at risk of
// Job Object termination when the calling shell exits. Any Job-contained caller prefers
// detached launch under Auto because nested outer Jobs may enforce KILL_ON_JOB_CLOSE
// even when the innermost Job reports 0x0 or SILENT_BREAKAWAY_OK (0x1000).
func HasKillOnCloseRisk(info JobProbeResult) bool {
	return info.InJob
}

// ResolveLaunchMode computes the effective launch mode, reason code, and optional warning.
func ResolveLaunchMode(requestedMode string, inKillOnCloseJob, desktopShellAvailable, inAnyJob bool) (LaunchModePlan, error) {
	_ = inAnyJob
	switch strings.ToLower(strings.TrimSpace(requestedMode)) {
	case "direct":
		return LaunchModePlan{Mode: "direct", Reason: "explicit_direct"}, nil
	case "detached":
		if !desktopShellAvailable {
			return LaunchModePlan{}, errors.New("Detached launch requested, but an interactive Windows Explorer desktop shell is unavailable in this session.")
		}
		return LaunchModePlan{Mode: "detached", Reason: "explicit_detached"}, nil
	case "auto":
		if !inKillOnCloseJob {
			return LaunchModePlan{Mode: "direct", Reason: "not_in_managed_job"}, nil
		}
		if desktopShellAvailable {
			return LaunchModePlan{Mode: "detached", Reason: "managed_job_detected"}, nil
		}
		return LaunchModePlan{
			Mode:    "direct",
			Reason:  "desktop_shell_unavailable_fallback",
			Warning: "Current shell runs inside a Windows Job Object and no interactive Explorer desktop shell was found; falling back to direct launch (the node may exit when the calling shell closes).",
		}, nil
	default:
		return LaunchModePlan{}, fmt.Errorf("Unsupported LaunchMode: %s", requestedMode)
	}
}

// VerifyDetachedLauncherTarget validates that launcherPath resolves to the exact non-reparse
// AsterhandLauncher.exe directly inside non-reparse installDir with strictly permitted arguments.
func VerifyDetachedLauncherTarget(installDir, launcherPath, arguments string) (VerifiedLauncherTarget, error) {
	if installDir == "" {
		return VerifiedLauncherTarget{}, fmt.Errorf("Installation directory is missing: %s", installDir)
	}
	dirMeta, err := lstatNoFollow(installDir)
	if err != nil {
		if winfs.IsNotExist(err) {
			return VerifiedLauncherTarget{}, fmt.Errorf("Installation directory is missing: %s", installDir)
		}
		return VerifiedLauncherTarget{}, err
	}
	if dirMeta.isReparse {
		return VerifiedLauncherTarget{}, fmt.Errorf("Refusing reparse-point installation directory for detached launch: %s", installDir)
	}
	if !dirMeta.isDir {
		return VerifiedLauncherTarget{}, fmt.Errorf("Installation directory is missing: %s", installDir)
	}
	if err := AssertNoReparseSegments(installDir); err != nil {
		return VerifiedLauncherTarget{}, fmt.Errorf("Refusing reparse-point installation directory for detached launch: %s (%w)", installDir, err)
	}
	canonInstall, err := CanonicalPath(installDir)
	if err != nil {
		return VerifiedLauncherTarget{}, err
	}
	expectedLauncher := filepath.Join(canonInstall, "AsterhandLauncher.exe")
	canonLauncherParent, err := CanonicalPath(filepath.Dir(launcherPath))
	if err != nil {
		return VerifiedLauncherTarget{}, err
	}
	actualNormalized := filepath.Join(canonLauncherParent, filepath.Base(launcherPath))
	if !PathEqual(actualNormalized, expectedLauncher) {
		return VerifiedLauncherTarget{}, fmt.Errorf("Detached launch only permits %s.", expectedLauncher)
	}
	fileMeta, err := lstatNoFollow(expectedLauncher)
	if err != nil {
		if winfs.IsNotExist(err) {
			return VerifiedLauncherTarget{}, fmt.Errorf("AsterhandLauncher.exe is missing: %s", expectedLauncher)
		}
		return VerifiedLauncherTarget{}, err
	}
	if fileMeta.isReparse {
		return VerifiedLauncherTarget{}, fmt.Errorf("Refusing reparse-point launcher executable: %s", expectedLauncher)
	}
	if fileMeta.isDir {
		return VerifiedLauncherTarget{}, fmt.Errorf("AsterhandLauncher.exe is missing: %s", expectedLauncher)
	}
	if arguments != "--quiet" && arguments != "--quiet --no-browser" {
		return VerifiedLauncherTarget{}, fmt.Errorf("Unsupported detached launcher arguments: %s", arguments)
	}
	return VerifiedLauncherTarget{
		InstallDir: canonInstall,
		Launcher:   expectedLauncher,
		Arguments:  arguments,
	}, nil
}

// ValidateLoopbackAddress verifies runtime.address is a bare loopback IP:port without
// userinfo, path, query, or fragment and returns its HTTP origin (http://<host>:<port>).
func ValidateLoopbackAddress(rawAddress string) (string, error) {
	u, err := url.Parse("http://" + rawAddress)
	if err != nil || u.Host == "" {
		return "", errors.New("The node address must be a loopback IP and port.")
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("The node address must be a loopback IP and port.")
	}
	host := u.Hostname()
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.IsLoopback() {
		return "", errors.New("The node address must be a loopback IP and port.")
	}
	return u.Scheme + "://" + u.Host, nil
}

// NewLocalNodeHTTPClient creates a no-proxy, no-redirect HTTP client with a cookie jar.
func NewLocalNodeHTTPClient() (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{Proxy: nil}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		Jar:       jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// InvokeNodeAPI sends a JSON request to the local node HTTP API with Origin and optional CSRF header.
func InvokeNodeAPI(client *http.Client, origin, reqPath, method string, body any, csrf string, out any) error {
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, origin+reqPath, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Origin", origin)
	if csrf != "" {
		req.Header.Set("X-Asterhand-CSRF", csrf)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Node API rejected %s (status %d).", reqPath, resp.StatusCode)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// VerifyNodeHealthAndLogin validates /health against config.json and runtimePID, then logs in via /api/login.
func VerifyNodeHealthAndLogin(dataDir, origin string, runtimePID int) (*http.Client, string, error) {
	client, err := NewLocalNodeHTTPClient()
	if err != nil {
		return nil, "", err
	}
	var health struct {
		NodeID string `json:"node_id"`
		PID    *int   `json:"pid"`
	}
	if err := InvokeNodeAPI(client, origin, "/health", http.MethodGet, nil, "", &health); err != nil {
		return nil, "", err
	}
	cfgRaw, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err != nil {
		return nil, "", err
	}
	var cfg struct {
		NodeID string `json:"node_id"`
	}
	if err := json.Unmarshal(stripUTF8BOM(cfgRaw), &cfg); err != nil {
		return nil, "", err
	}
	if cfg.NodeID == "" || health.NodeID != cfg.NodeID || (health.PID != nil && *health.PID != runtimePID) {
		return nil, "", errors.New("The node health identity does not match the installation.")
	}
	tokenBytes, err := os.ReadFile(filepath.Join(dataDir, "web-login.token"))
	if err != nil {
		return nil, "", err
	}
	var loginResp struct {
		CSRF string `json:"csrf"`
	}
	if err := InvokeNodeAPI(client, origin, "/api/login", http.MethodPost, map[string]string{"token": string(tokenBytes)}, "", &loginResp); err != nil {
		return nil, "", err
	}
	return client, loginResp.CSRF, nil
}

// GetRunningNodeContext inspects runtime.json, validates the live process belongs to installDir,
// validates loopback health and login, and returns an authenticated RunningNodeContext.
func GetRunningNodeContext(dataDir, installDir, expectedExecutable string) (*RunningNodeContext, error) {
	runtimePath := filepath.Join(dataDir, "runtime.json")
	raw, err := os.ReadFile(runtimePath)
	if err != nil {
		if winfs.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var rt struct {
		PID     int    `json:"pid"`
		Address string `json:"address"`
	}
	if err := json.Unmarshal(stripUTF8BOM(raw), &rt); err != nil {
		return nil, err
	}
	if rt.PID <= 0 {
		return nil, errors.New("Invalid node process ID; inspect runtime.json.")
	}
	procInfo, err := InspectProcess(rt.PID)
	if err != nil {
		return nil, err
	}
	if !procInfo.Running {
		return nil, nil
	}

	versionsCanon, err := CanonicalPath(filepath.Join(installDir, "versions"))
	if err != nil {
		return nil, err
	}
	parentCanon, err := CanonicalPath(filepath.Dir(procInfo.Executable))
	if err != nil {
		return nil, err
	}
	if PathEqual(parentCanon, versionsCanon) || !TestPathInside(parentCanon, versionsCanon) {
		return nil, errors.New("The running process is outside this installation versions directory.")
	}
	if !strings.EqualFold(filepath.Base(procInfo.Executable), "asterhand.exe") {
		return nil, errors.New("The running process is not owned by this installation.")
	}
	if expectedExecutable != "" && !PathEqual(procInfo.Executable, expectedExecutable) {
		return nil, errors.New("Startup reused a different installation version.")
	}
	still, err := LaunchStillRunning(rt.PID, procInfo.Created, procInfo.Executable)
	if err != nil {
		return nil, err
	}
	if !still {
		return nil, errors.New("Node process identity changed.")
	}
	origin, err := ValidateLoopbackAddress(rt.Address)
	if err != nil {
		return nil, err
	}
	client, csrf, err := VerifyNodeHealthAndLogin(dataDir, origin, rt.PID)
	if err != nil {
		return nil, err
	}
	still, err = LaunchStillRunning(rt.PID, procInfo.Created, procInfo.Executable)
	if err != nil {
		return nil, err
	}
	if !still {
		return nil, errors.New("Node process identity changed.")
	}
	return &RunningNodeContext{
		PID:        rt.PID,
		Created:    procInfo.Created,
		Origin:     origin,
		Executable: procInfo.Executable,
		CSRF:       csrf,
		Client:     client,
	}, nil
}

// TestLaunchStateAlive reports whether launch-state.json references a still-running launcher process.
func TestLaunchStateAlive(dataDir string) bool {
	raw, err := os.ReadFile(filepath.Join(dataDir, "launch-state.json"))
	if err != nil {
		return false
	}
	var rec struct {
		PID        int    `json:"pid"`
		Created    int64  `json:"created"`
		Executable string `json:"executable"`
	}
	if json.Unmarshal(stripUTF8BOM(raw), &rec) != nil || rec.PID <= 0 || rec.Created <= 0 || !filepath.IsAbs(rec.Executable) {
		return false
	}
	still, err := LaunchStillRunning(rec.PID, rec.Created, rec.Executable)
	return err == nil && still
}

// StartInstalledNode launches the installed node (direct or detached) and verifies its live
// process identity, Job detachment (when detached), and /api/info source_sha256 digest.
func StartInstalledNode(opts StartOptions) (StartResult, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.LaunchMode))
	if mode == "" {
		mode = "detached"
	}
	if mode != "direct" && mode != "detached" {
		return StartResult{}, fmt.Errorf("Unsupported launch start mode: %s", opts.LaunchMode)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 45 * time.Second
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 250 * time.Millisecond
	}
	if opts.EarlyLogGrace <= 0 {
		opts.EarlyLogGrace = 2 * time.Second
	}

	recordPath := filepath.Join(opts.InstallDir, "installation.json")
	recRaw, err := os.ReadFile(recordPath)
	if err != nil {
		if winfs.IsNotExist(err) {
			return StartResult{}, fmt.Errorf("Installation record is missing: %s", recordPath)
		}
		return StartResult{}, err
	}
	var rec struct {
		Schema     int    `json:"schema"`
		Version    string `json:"version"`
		Data       string `json:"data"`
		Executable string `json:"executable"`
	}
	if err := json.Unmarshal(stripUTF8BOM(recRaw), &rec); err != nil {
		return StartResult{}, errors.New("Invalid installation.json record.")
	}
	if rec.Schema != 1 || rec.Version == "" || !filepath.IsAbs(rec.Data) || !filepath.IsAbs(rec.Executable) {
		return StartResult{}, errors.New("Invalid installation.json record.")
	}

	// A silent start can still open the management window later. Validate
	// the installed helper before either launch path can start a process.
	host, err := bundleverify.VerifyManagementHost(filepath.Dir(rec.Executable), rec.Version, opts.ExpectedSourceDigest)
	if err != nil {
		return StartResult{}, err
	}
	defer host.Close()

	logSnap := snapshotLogs([]string{
		filepath.Join(rec.Data, "launcher.log"),
		filepath.Join(opts.InstallDir, "launcher.log"),
	})

	if err := triggerNodeLaunch(opts, mode); err != nil {
		return StartResult{}, err
	}
	return waitAndVerifyStartedNode(opts, mode, rec.Data, rec.Executable, logSnap)
}

func triggerNodeLaunch(opts StartOptions, mode string) error {
	launchArgs := "--quiet"
	if opts.NoBrowser {
		launchArgs = "--quiet --no-browser"
	}
	if mode == "detached" {
		launcherPath := filepath.Join(opts.InstallDir, "AsterhandLauncher.exe")
		checked, err := VerifyDetachedLauncherTarget(opts.InstallDir, launcherPath, launchArgs)
		if err != nil {
			return err
		}
		fn := opts.DetachedLaunchFn
		if fn == nil {
			fn = ShellExecuteViaExplorer
		}
		return fn(checked.Launcher, checked.Arguments, checked.InstallDir)
	}
	fn := opts.DirectLaunchFn
	if fn == nil {
		fn = runDirectStartScript
	}
	return fn(opts.InstallDir, opts.NoBrowser)
}

func runDirectStartScript(installDir string, noBrowser bool) error {
	shellExe, err := exec.LookPath("pwsh")
	if err != nil {
		shellExe, err = exec.LookPath("powershell")
		if err != nil {
			return fmt.Errorf("direct launch requires pwsh or powershell: %w", err)
		}
	}
	args := []string{"-NoProfile", "-File", filepath.Join(installDir, "start.ps1")}
	if noBrowser {
		args = append(args, "-NoBrowser")
	}
	cmd := exec.Command(shellExe, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("direct start.ps1 failed: %s (%w)", msg, err)
		}
		return fmt.Errorf("direct start.ps1 failed: %w", err)
	}
	return nil
}

func waitAndVerifyStartedNode(opts StartOptions, mode, dataDir, expectedExe string, logSnap map[string]int64) (StartResult, error) {
	probeFn := opts.ProbeRunningFn
	if probeFn == nil {
		probeFn = GetRunningNodeContext
	}
	jobCheckFn := opts.JobCheckFn
	if jobCheckFn == nil {
		jobCheckFn = CheckProcessInCurrentJob
	}
	aliveFn := opts.LaunchAliveFn
	if aliveFn == nil {
		aliveFn = TestLaunchStateAlive
	}

	startTime := time.Now()
	deadline := startTime.Add(opts.Timeout)
	var lastErr error

	for {
		ctx, err := probeFn(dataDir, opts.InstallDir, expectedExe)
		if err != nil {
			lastErr = err
		} else if ctx != nil {
			return verifyStartedContext(ctx, opts, mode, jobCheckFn)
		}
		if time.Since(startTime) >= opts.EarlyLogGrace {
			if delta := readLogDelta(logSnap); delta != "" && !aliveFn(dataDir) {
				return StartResult{}, fmt.Errorf("Detached launcher reported an error: %s", delta)
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(opts.PollInterval)
	}

	secs := int(opts.Timeout.Seconds())
	if deltaTail := readLogDelta(logSnap); deltaTail != "" {
		return StartResult{}, fmt.Errorf("Installed node did not become ready within %ds. Launcher log: %s", secs, deltaTail)
	}
	if lastErr != nil {
		return StartResult{}, fmt.Errorf("Installed node verification did not succeed within %ds: %v", secs, lastErr)
	}
	return StartResult{}, fmt.Errorf("Installed node did not become ready within %ds.", secs)
}

func resolveCallerAndSelfJobState(opts StartOptions) (callerInJob, selfInJob bool) {
	if opts.CallerInJobKnown {
		callerInJob = opts.CallerInJob
	} else if opts.CallerPID > 0 {
		callerFn := opts.CallerInJobFn
		if callerFn == nil {
			callerFn = func(pid int) bool { return ProbeJob(pid, 0).InJob }
		}
		callerInJob = callerFn(opts.CallerPID)
	}
	selfFn := opts.SelfInJobFn
	if selfFn == nil {
		selfFn = func() bool { return ProbeJob(0, 0).InJob }
	}
	selfInJob = selfFn()
	return callerInJob, selfInJob
}

func verifyStartedContext(ctx *RunningNodeContext, opts StartOptions, mode string, jobCheckFn func(int) string) (StartResult, error) {
	jobCheck := ""
	warning := ""
	if mode == "detached" {
		callerInJob, selfInJob := resolveCallerAndSelfJobState(opts)
		if callerInJob && !selfInJob {
			jobCheck = "query_unavailable"
		} else {
			jobCheck = jobCheckFn(ctx.PID)
		}
		if jobCheck == "in_current_job" {
			desktopEntry := opts.DesktopEntryFn
			if desktopEntry == nil {
				desktopEntry = isDesktopInstallEntry
			}
			if !opts.AutoSelected || !desktopEntry(opts.CallerPID) {
				return StartResult{}, errors.New("Detached node process is still attached to the caller Job Object.")
			}
			jobCheck = "desktop_job"
		}
		if jobCheck == "query_unavailable" {
			warning = "Caller Job PID list query is unavailable; verified Explorer COM launch and /api/info source digest (Job detachment could not be verified directly)."
		}
	}
	var info struct {
		SourceSHA256 string `json:"source_sha256"`
	}
	if err := InvokeNodeAPI(ctx.Client, ctx.Origin, "/api/info", http.MethodGet, nil, "", &info); err != nil {
		return StartResult{}, err
	}
	if !strings.EqualFold(info.SourceSHA256, opts.ExpectedSourceDigest) {
		return StartResult{}, errors.New("Running node source digest does not match the intended build.")
	}
	return StartResult{
		Started:      true,
		Mode:         mode,
		PID:          ctx.PID,
		Origin:       ctx.Origin,
		Executable:   ctx.Executable,
		SourceSHA256: info.SourceSHA256,
		JobCheck:     jobCheck,
		Warning:      warning,
	}, nil
}

func snapshotLogs(paths []string) map[string]int64 {
	snap := make(map[string]int64, len(paths))
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			snap[p] = info.Size()
		} else {
			snap[p] = 0
		}
	}
	return snap
}

func readLogDelta(snap map[string]int64) string {
	var messages []string
	for p, prev := range snap {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= prev {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		_, seekErr := f.Seek(prev, io.SeekStart)
		var data []byte
		if seekErr == nil {
			data, _ = io.ReadAll(f)
		}
		_ = f.Close()
		delta := strings.TrimSpace(string(data))
		if delta != "" {
			messages = append(messages, fmt.Sprintf("%s: %s", p, delta))
		}
	}
	return strings.Join(messages, "; ")
}
