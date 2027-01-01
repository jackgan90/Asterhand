package devtool

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHasKillOnCloseRiskMatrix(t *testing.T) {
	cases := []struct {
		name string
		info JobProbeResult
		want bool
	}{
		{
			name: "kill_on_close_and_breakaway_0x2800",
			info: JobProbeResult{InJob: true, QueryOK: true, LimitFlags: 0x2800, KillOnClose: true, BreakawayOK: true},
			want: true,
		},
		{
			name: "nested_job_innermost_0x0",
			info: JobProbeResult{InJob: true, QueryOK: true, LimitFlags: 0x0},
			want: true,
		},
		{
			name: "innermost_silent_breakaway_0x3000",
			info: JobProbeResult{InJob: true, QueryOK: true, LimitFlags: 0x3000, KillOnClose: true, SilentBreakawayOK: true},
			want: true,
		},
		{
			name: "outside_any_job",
			info: JobProbeResult{InJob: false, QueryOK: false, LimitFlags: 0x0},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := HasKillOnCloseRisk(tc.info); got != tc.want {
			t.Errorf("%s: HasKillOnCloseRisk() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestResolveLaunchModeMatrix(t *testing.T) {
	p1, err := ResolveLaunchMode("Auto", true, true, true)
	if err != nil || p1.Mode != "detached" || p1.Reason != "managed_job_detected" || p1.Warning != "" {
		t.Fatalf("Auto+job+shell mismatch: %+v err=%v", p1, err)
	}
	p2, err := ResolveLaunchMode("Auto", true, false, true)
	if err != nil || p2.Mode != "direct" || p2.Reason != "desktop_shell_unavailable_fallback" || p2.Warning == "" {
		t.Fatalf("Auto+job+noshell mismatch: %+v err=%v", p2, err)
	}
	p3, err := ResolveLaunchMode("Auto", false, true, false)
	if err != nil || p3.Mode != "direct" || p3.Reason != "not_in_managed_job" || p3.Warning != "" {
		t.Fatalf("Auto+nojob+shell mismatch: %+v err=%v", p3, err)
	}
	p4, err := ResolveLaunchMode("Direct", true, true, true)
	if err != nil || p4.Mode != "direct" || p4.Reason != "explicit_direct" || p4.Warning != "" {
		t.Fatalf("Direct override mismatch: %+v err=%v", p4, err)
	}
	p5, err := ResolveLaunchMode("Detached", false, true, false)
	if err != nil || p5.Mode != "detached" || p5.Reason != "explicit_detached" {
		t.Fatalf("Detached with shell mismatch: %+v err=%v", p5, err)
	}
	if _, err := ResolveLaunchMode("Detached", false, false, false); err == nil || !strings.Contains(err.Error(), "desktop shell is unavailable") {
		t.Fatalf("Detached without shell must fail, got %v", err)
	}
	if _, err := ResolveLaunchMode("Bogus", false, true, false); err == nil || !strings.Contains(err.Error(), "Unsupported LaunchMode") {
		t.Fatalf("unsupported mode must fail, got %v", err)
	}
}

func TestVerifyDetachedLauncherTargetMatrix(t *testing.T) {
	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "install")
	validLauncher := filepath.Join(installDir, "AsterhandLauncher.exe")
	evilExe := filepath.Join(installDir, "evil.exe")
	outsideLauncher := filepath.Join(tmp, "AsterhandLauncher.exe")
	writeTestFile(t, validLauncher, "stub")
	writeTestFile(t, evilExe, "stub")
	writeTestFile(t, outsideLauncher, "stub")

	ok1, err := VerifyDetachedLauncherTarget(installDir, validLauncher, "--quiet")
	if err != nil || ok1.Arguments != "--quiet" {
		t.Fatalf("expected --quiet accepted: %+v err=%v", ok1, err)
	}
	ok2, err := VerifyDetachedLauncherTarget(installDir, validLauncher, "--quiet --no-browser")
	if err != nil || ok2.Arguments != "--quiet --no-browser" {
		t.Fatalf("expected --quiet --no-browser accepted: %+v err=%v", ok2, err)
	}
	if _, err := VerifyDetachedLauncherTarget(installDir, evilExe, "--quiet"); err == nil || !strings.Contains(err.Error(), "only permits") {
		t.Fatalf("expected evil.exe rejected, got %v", err)
	}
	if _, err := VerifyDetachedLauncherTarget(installDir, outsideLauncher, "--quiet"); err == nil || !strings.Contains(err.Error(), "only permits") {
		t.Fatalf("expected outside launcher rejected, got %v", err)
	}
	if _, err := VerifyDetachedLauncherTarget(installDir, validLauncher, "--quiet --arbitrary"); err == nil || !strings.Contains(err.Error(), "Unsupported detached launcher arguments") {
		t.Fatalf("expected unsupported args rejected, got %v", err)
	}
	if _, err := VerifyDetachedLauncherTarget(filepath.Join(tmp, "missing"), validLauncher, "--quiet"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected missing install dir rejected, got %v", err)
	}
}

func TestValidateLoopbackAddress(t *testing.T) {
	for _, valid := range []string{"127.0.0.1:8080", "[::1]:9000"} {
		if origin, err := ValidateLoopbackAddress(valid); err != nil || origin != "http://"+valid {
			t.Fatalf("expected loopback %q valid, got origin=%q err=%v", valid, origin, err)
		}
	}
	for _, bad := range []string{"localhost:8080", "192.168.1.5:8080", "user@127.0.0.1:8080", "127.0.0.1:8080/extra", "127.0.0.1:8080?x=1", "127.0.0.1:8080#frag"} {
		if _, err := ValidateLoopbackAddress(bad); err == nil {
			t.Fatalf("expected non-loopback/malformed address %q rejected", bad)
		}
	}
}

type testNodeFixture struct {
	installDir     string
	dataDir        string
	expectedDigest string
	servedDigest   *string
	probeOK        func(string, string, string) (*RunningNodeContext, error)
}

func newTestNodeFixture(t *testing.T) testNodeFixture {
	t.Helper()
	const (
		expectedDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		nodeID         = "node-test-123"
		loginToken     = "secret-local-token"
		nodePID        = 4242
	)
	servedDigest := expectedDigest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"node_id": nodeID, "pid": nodePID})
		case "/api/login":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["token"] != loginToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "asterhand_session", Value: "ok", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]string{"csrf": "csrf-xyz"})
		case "/api/info":
			c, err := r.Cookie("asterhand_session")
			if err != nil || c.Value != "ok" {
				http.Error(w, "missing cookie", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"source_sha256": servedDigest})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "install")
	dataDir := filepath.Join(tmp, "data")
	expectedExe := filepath.Join(installDir, "versions", "v1", "asterhand.exe")
	writeTestFile(t, filepath.Join(installDir, "AsterhandLauncher.exe"), "launcher")
	writeTestFile(t, expectedExe, "node")
	writeManagementHost(t, filepath.Dir(expectedExe), expectedDigest)
	writeTestFile(t, filepath.Join(dataDir, "config.json"), `{"node_id":"`+nodeID+`"}`)
	writeTestFile(t, filepath.Join(dataDir, "web-login.token"), loginToken)
	if err := WriteRecord(map[string]any{"schema": 1, "version": "1.0.0", "data": dataDir, "executable": expectedExe}, filepath.Join(installDir, "installation.json")); err != nil {
		t.Fatal(err)
	}

	origin := srv.URL
	return testNodeFixture{
		installDir:     installDir,
		dataDir:        dataDir,
		expectedDigest: expectedDigest,
		servedDigest:   &servedDigest,
		probeOK: func(dDir, _, expExe string) (*RunningNodeContext, error) {
			client, csrf, err := VerifyNodeHealthAndLogin(dDir, origin, nodePID)
			if err != nil {
				return nil, err
			}
			return &RunningNodeContext{PID: nodePID, Origin: origin, Executable: expExe, CSRF: csrf, Client: client}, nil
		},
	}
}

func TestStartInstalledNodeRequiresManagementHostBeforeLaunch(t *testing.T) {
	for _, fault := range []string{"missing", "corrupt", "wrong-source"} {
		t.Run(fault, func(t *testing.T) {
			fx := newTestNodeFixture(t)
			dir := filepath.Join(fx.installDir, "versions", "v1")
			switch fault {
			case "missing":
				if err := os.Remove(filepath.Join(dir, "management-host.json")); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				writeTestFile(t, filepath.Join(dir, "AsterhandManagementHost.exe"), "bad")
			case "wrong-source":
				writeManagementHost(t, dir, strings.Repeat("f", 64))
			}
			for _, mode := range []string{"direct", "detached"} {
				res, err := StartInstalledNode(StartOptions{
					InstallDir: fx.installDir, ExpectedSourceDigest: fx.expectedDigest,
					LaunchMode: mode, NoBrowser: true,
					DirectLaunchFn: func(string, bool) error {
						t.Fatal("direct launch before verification")
						return nil
					},
					DetachedLaunchFn: func(string, string, string) error {
						t.Fatal("detached launch before verification")
						return nil
					},
				})
				if err == nil || res.Started {
					t.Fatalf("%s accepted %s management host: %+v", mode, fault, res)
				}
			}
		})
	}
}

func TestStartInstalledNodeHTTPVerification(t *testing.T) {
	fx := newTestNodeFixture(t)

	launchedArgs := ""
	res, err := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		NoBrowser:            true,
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DetachedLaunchFn: func(_, args, _ string) error {
			launchedArgs = args
			return nil
		},
		ProbeRunningFn: fx.probeOK,
		JobCheckFn:     func(int) string { return "not_in_innermost_job" },
	})
	if err != nil || !res.Started || res.SourceSHA256 != fx.expectedDigest || launchedArgs != "--quiet --no-browser" || res.Warning != "" {
		t.Fatalf("detached happy path failed: res=%+v args=%q err=%v", res, launchedArgs, err)
	}

	resWarn, err := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DetachedLaunchFn:     func(string, string, string) error { return nil },
		ProbeRunningFn:       fx.probeOK,
		JobCheckFn:           func(int) string { return "query_unavailable" },
	})
	if err != nil || !resWarn.Started || !strings.Contains(resWarn.Warning, "unavailable") {
		t.Fatalf("expected warning on query_unavailable: res=%+v err=%v", resWarn, err)
	}
}

func TestDetachedDesktopJobVerification(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		auto, desktop, mismatch, wantPass bool
	}{
		{name: "auto desktop", auto: true, desktop: true, wantPass: true},
		{name: "auto managed host", auto: true},
		{name: "explicit detached stays strict", desktop: true},
		{name: "auto desktop wrong source", auto: true, desktop: true, mismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newTestNodeFixture(t)
			if tc.mismatch {
				*fx.servedDigest = strings.Repeat("b", 64)
			}
			detached, checked := false, false
			res, err := StartInstalledNode(StartOptions{
				InstallDir: fx.installDir, ExpectedSourceDigest: fx.expectedDigest,
				LaunchMode: "detached", AutoSelected: tc.auto, CallerPID: 123,
				CallerInJobKnown: true, CallerInJob: true, SelfInJobFn: func() bool { return true },
				DetachedLaunchFn: func(_, args, _ string) error {
					detached = args == "--quiet"
					return nil
				},
				ProbeRunningFn: fx.probeOK,
				JobCheckFn: func(pid int) string {
					if pid != 4242 {
						t.Fatalf("unexpected node PID %d", pid)
					}
					return "in_current_job"
				},
				DesktopEntryFn: func(pid int) bool {
					checked = true
					return pid == 123 && tc.desktop
				},
			})
			if !detached || checked != tc.auto {
				t.Fatalf("detached=%v desktop check=%v, auto=%v", detached, checked, tc.auto)
			}
			if tc.wantPass {
				if err != nil || !res.Started || res.JobCheck != "desktop_job" || res.SourceSHA256 != fx.expectedDigest || res.Warning != "" {
					t.Fatalf("shared desktop Job verification: %+v err=%v", res, err)
				}
				return
			}
			want := "still attached to the caller Job Object"
			if tc.mismatch {
				want = "does not match the intended build"
			}
			if err == nil || !strings.Contains(err.Error(), want) || res.Started {
				t.Fatalf("want %q, got %+v err=%v", want, res, err)
			}
		})
	}
}

func TestStartInstalledNodeJobMismatchAndLogErrors(t *testing.T) {
	fx := newTestNodeFixture(t)

	_, err := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DetachedLaunchFn:     func(string, string, string) error { return nil },
		ProbeRunningFn:       fx.probeOK,
		JobCheckFn:           func(int) string { return "in_current_job" },
	})
	if err == nil || !strings.Contains(err.Error(), "still attached to the caller Job Object") {
		t.Fatalf("expected attached-to-job error, got %v", err)
	}

	*fx.servedDigest = strings.Repeat("b", 64)
	_, err = StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "direct",
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DirectLaunchFn:       func(string, bool) error { return nil },
		ProbeRunningFn:       fx.probeOK,
	})
	if err == nil || !strings.Contains(err.Error(), "does not match the intended build") {
		t.Fatalf("expected source digest mismatch error, got %v", err)
	}

	*fx.servedDigest = fx.expectedDigest
	_, err = StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		Timeout:              5 * time.Second,
		PollInterval:         20 * time.Millisecond,
		EarlyLogGrace:        30 * time.Millisecond,
		DetachedLaunchFn: func(string, string, string) error {
			writeTestFile(t, filepath.Join(fx.dataDir, "launcher.log"), "port already in use\n")
			return nil
		},
		ProbeRunningFn: func(string, string, string) (*RunningNodeContext, error) { return nil, nil },
		LaunchAliveFn:  func(string) bool { return false },
	})
	if err == nil || !strings.Contains(err.Error(), "Detached launcher reported an error") || !strings.Contains(err.Error(), "port already in use") {
		t.Fatalf("expected early launcher log failure, got %v", err)
	}
}

func TestStartInstalledNodeDecodesUTF8BOMInstallationRecord(t *testing.T) {
	fx := newTestNodeFixture(t)
	recordPath := filepath.Join(fx.installDir, "installation.json")
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	bomRaw := append([]byte{0xEF, 0xBB, 0xBF}, raw...)
	if err := os.WriteFile(recordPath, bomRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "direct",
		NoBrowser:            true,
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DirectLaunchFn:       func(string, bool) error { return nil },
		ProbeRunningFn:       fx.probeOK,
	})
	if err != nil || !res.Started || res.SourceSHA256 != fx.expectedDigest {
		t.Fatalf("StartInstalledNode failed on UTF-8 BOM installation.json: res=%+v err=%v", res, err)
	}
}

func TestStartInstalledNodeCallerInJobBrokenAwayReturnsQueryUnavailable(t *testing.T) {
	fx := newTestNodeFixture(t)

	// Explicit CallerInJob=true while helper broke away (SelfInJob=false) must report query_unavailable + warning.
	resFlag, err := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		CallerInJob:          true,
		CallerInJobKnown:     true,
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DetachedLaunchFn:     func(string, string, string) error { return nil },
		ProbeRunningFn:       fx.probeOK,
		SelfInJobFn:          func() bool { return false },
		JobCheckFn:           func(int) string { return "not_in_job" },
	})
	if err != nil || !resFlag.Started || resFlag.JobCheck != "query_unavailable" || !strings.Contains(resFlag.Warning, "unavailable") {
		t.Fatalf("expected query_unavailable + warning when callerInJob && !selfInJob (flag): res=%+v err=%v", resFlag, err)
	}

	// CallerPID probed as in-job while helper broke away (SelfInJob=false) must likewise report query_unavailable + warning.
	probedPID := 0
	resPID, err := StartInstalledNode(StartOptions{
		InstallDir:           fx.installDir,
		ExpectedSourceDigest: fx.expectedDigest,
		LaunchMode:           "detached",
		CallerPID:            4242,
		Timeout:              3 * time.Second,
		PollInterval:         20 * time.Millisecond,
		DetachedLaunchFn:     func(string, string, string) error { return nil },
		ProbeRunningFn:       fx.probeOK,
		CallerInJobFn:        func(pid int) bool { probedPID = pid; return true },
		SelfInJobFn:          func() bool { return false },
		JobCheckFn:           func(int) string { return "not_in_job" },
	})
	if err != nil || !resPID.Started || probedPID != 4242 || resPID.JobCheck != "query_unavailable" || !strings.Contains(resPID.Warning, "unavailable") {
		t.Fatalf("expected query_unavailable + warning when callerPID is in Job && !selfInJob: pid=%d res=%+v err=%v", probedPID, resPID, err)
	}
}
