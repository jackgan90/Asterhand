package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func buildDevCLI(t *testing.T) string {
	t.Helper()
	binName := "asterhand-dev"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	outPath := filepath.Join(t.TempDir(), binName)
	cmd := exec.Command("go", "build", "-o", outPath, ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build cmd/asterhand-dev failed: %v\n%s", err, string(out))
	}
	return outPath
}

func runCLI(t *testing.T, bin string, stdin string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if len(env) > 0 {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("exec %v failed: %v", args, err)
		}
	}
	return stdout.String(), stderr.String(), code
}

func decodeJSONMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("decode JSON %q: %v", raw, err)
	}
	return m
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeCLIManagementHost(t *testing.T, dir, source string) {
	t.Helper()
	const body = "management fixture"
	writeFile(t, filepath.Join(dir, "AsterhandManagementHost.exe"), body)
	writeFile(t, filepath.Join(dir, "management-host.json"), fmt.Sprintf(
		`{"schema":1,"version":"1.0.0","source_sha256":%q,"sha256":"%x"}`, source, sha256.Sum256([]byte(body))))
}

func TestCLIVersionAndCacheSubcommands(t *testing.T) {
	bin := buildDevCLI(t)
	tmp := t.TempDir()

	// version
	stdout, stderr, code := runCLI(t, bin, "", nil, "version")
	if code != 0 || stderr != "" {
		t.Fatalf("version failed: code=%d stderr=%q", code, stderr)
	}
	verMap := decodeJSONMap(t, stdout)
	if ver, ok := verMap["version"].(string); !ok || ver == "" {
		t.Fatalf("expected non-empty string version: %+v", verMap)
	}

	// cache resolve-dir
	explicitDir := filepath.Join(tmp, "explicit-cache")
	stdout, _, code = runCLI(t, bin, "", nil, "cache", "resolve-dir", "--explicit", explicitDir)
	if code != 0 {
		t.Fatalf("resolve-dir explicit failed: code=%d", code)
	}
	rd := decodeJSONMap(t, stdout)
	if rd["is_default"] != false || !strings.EqualFold(rd["path"].(string), explicitDir) {
		t.Fatalf("unexpected resolve-dir output: %+v", rd)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "resolve-dir", "--explicit", "")
	if code == 0 || !strings.Contains(stderr, "must not be empty") {
		t.Fatalf("expected empty --explicit failure, code=%d stderr=%q", code, stderr)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "resolve-dir", "--explicit", "relative/dir")
	if code == 0 || !strings.Contains(stderr, "absolute path") {
		t.Fatalf("expected relative path failure, code=%d stderr=%q", code, stderr)
	}

	// cache assert-separate, assert-subpath, check-no-reparse
	repoDir := filepath.Join(tmp, "repo")
	installDir := filepath.Join(tmp, "install")
	dataDir := filepath.Join(tmp, "data")
	wsDir := filepath.Join(tmp, "ws")
	for _, d := range []string{repoDir, installDir, dataDir, wsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "assert-separate", "--workspace", wsDir, "--repo", repoDir, "--install", installDir, "--data", dataDir)
	if code != 0 {
		t.Fatalf("assert-separate failed: %s", stderr)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "assert-separate", "--workspace", filepath.Join(installDir, "sub"), "--repo", repoDir, "--install", installDir, "--data", dataDir)
	if code == 0 || !strings.Contains(stderr, "must be separate") {
		t.Fatalf("expected overlap error, code=%d stderr=%q", code, stderr)
	}

	stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "assert-subpath", "--workspace", wsDir, "--rel", "runs/r1", "--kind", "Directory")
	if code != 0 {
		t.Fatalf("assert-subpath failed: %s", stderr)
	}
	if !strings.HasSuffix(strings.ToLower(decodeJSONMap(t, stdout)["path"].(string)), filepath.Join("runs", "r1")) {
		t.Fatalf("unexpected subpath: %s", stdout)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "assert-subpath", "--workspace", wsDir, "--rel", "../escape", "--kind", "File")
	if code == 0 || !strings.Contains(stderr, "Invalid local cache subpath") {
		t.Fatalf("expected traversal rejection, code=%d stderr=%q", code, stderr)
	}

	_, stderr, code = runCLI(t, bin, "", nil, "cache", "check-no-reparse", "--path", wsDir)
	if code != 0 {
		t.Fatalf("check-no-reparse failed: %s", stderr)
	}

	// cache write-record, copy-tree, move-dir, remove-tree
	recPath := filepath.Join(wsDir, "rec.json")
	_, stderr, code = runCLI(t, bin, `{"schema":1,"ok":true}`, nil, "cache", "write-record", "--path", recPath)
	if code != 0 {
		t.Fatalf("write-record stdin failed: %s", stderr)
	}
	srcTree := filepath.Join(tmp, "src-tree")
	writeFile(t, filepath.Join(srcTree, "a.txt"), "alpha")
	dstTree := filepath.Join(wsDir, "copied-tree")
	stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "copy-tree", "--src", srcTree, "--dst", dstTree, "--root", wsDir)
	if code != 0 || decodeJSONMap(t, stdout)["copied_files"].(float64) != 1 {
		t.Fatalf("copy-tree failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	movedTree := filepath.Join(wsDir, "moved-tree")
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "move-dir", "--src", dstTree, "--dst", movedTree, "--label", "test tree")
	if code != 0 {
		t.Fatalf("move-dir failed: %s", stderr)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "remove-tree", "--path", movedTree, "--root", wsDir)
	if code != 0 {
		t.Fatalf("remove-tree failed: %s", stderr)
	}
	if _, err := os.Stat(movedTree); !os.IsNotExist(err) {
		t.Fatalf("expected movedTree deleted, err=%v", err)
	}
}

func TestCLIAppCacheAndGoToolchainSubcommands(t *testing.T) {
	bin := buildDevCLI(t)
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	src := strings.Repeat("a", 64)
	dep := strings.Repeat("b", 64)
	appDir := filepath.Join(ws, "applications", src+"-"+dep)

	writeFile(t, filepath.Join(appDir, "asterhand.exe"), "bin-data")
	writeFile(t, filepath.Join(appDir, "input-host.json"), `{"schema":1,"version":"1.0.0","source_sha256":"`+src+`"}`)

	if _, stderr, code := runCLI(t, bin, "", nil, "cache", "app-receipt", "--dir", appDir, "--source", src, "--dep-key", dep); code == 0 || stderr == "" {
		t.Fatal("app-receipt accepted old build without a management host")
	}
	writeCLIManagementHost(t, appDir, src)

	// app-receipt + verify-digests + app-save + app-find
	receiptJSON, stderr, code := runCLI(t, bin, "", nil, "cache", "app-receipt", "--dir", appDir, "--source", src, "--dep-key", dep)
	if code != 0 {
		t.Fatalf("app-receipt failed: %s", stderr)
	}
	stdout, stderr, code := runCLI(t, bin, receiptJSON, nil, "cache", "verify-digests", "--root", appDir)
	if code != 0 || decodeJSONMap(t, stdout)["verified_count"].(float64) != 4 {
		t.Fatalf("verify-digests failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "app-save", "--workspace", ws, "--dir", appDir, "--max-entries", "5")
	if code != 0 {
		t.Fatalf("app-save failed: %s", stderr)
	}
	stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "app-find", "--workspace", ws, "--source", src, "--dep-key", dep)
	if code != 0 || decodeJSONMap(t, stdout)["found"] != true {
		t.Fatalf("app-find failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "app-index", "--workspace", ws)
	if code != 0 {
		t.Fatalf("app-index failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	idxMap := decodeJSONMap(t, stdout)
	entriesMap, ok := idxMap["entries"].(map[string]any)
	if !ok || entriesMap[src+"-"+dep] == nil {
		t.Fatalf("app-index missing saved key: %+v", idxMap)
	}

	// Tamper binary and confirm app-find rejects.
	writeFile(t, filepath.Join(appDir, "asterhand.exe"), "tampered")
	stdout, _, code = runCLI(t, bin, "", nil, "cache", "app-find", "--workspace", ws, "--source", src, "--dep-key", dep)
	if code != 0 || decodeJSONMap(t, stdout)["found"] != false {
		t.Fatalf("app-find should reject tampered file: code=%d stdout=%s", code, stdout)
	}

	// legacy-roots, go-test-version, go-write-receipt, go-find, go-import-cache
	stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "legacy-roots", "--repo", tmp)
	if code != 0 || len(decodeJSONMap(t, stdout)["roots"].([]any)) < 1 {
		t.Fatalf("legacy-roots failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	goExe, err := exec.LookPath("go")
	if err == nil {
		verOut, _ := exec.Command(goExe, "version").Output()
		fields := strings.Fields(string(verOut))
		if len(fields) >= 3 && strings.HasPrefix(fields[2], "go") {
			actualVer := strings.TrimPrefix(fields[2], "go")
			stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "go-test-version", "--go", goExe, "--version", actualVer)
			if code != 0 || decodeJSONMap(t, stdout)["ok"] != true {
				t.Fatalf("go-test-version true check failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
			}
			stdout, _, code = runCLI(t, bin, "", nil, "cache", "go-test-version", "--go", goExe, "--version", "9.99.99")
			if code != 0 || decodeJSONMap(t, stdout)["ok"] != false {
				t.Fatalf("go-test-version false check failed: code=%d stdout=%s", code, stdout)
			}
		}
	}

	tcDir := filepath.Join(ws, "toolchains", "go", "1.27.3")
	writeFile(t, filepath.Join(tcDir, "toolchain", "go", "VERSION"), "go1.27.3")
	writeFile(t, filepath.Join(tcDir, "toolchain", "go", "bin", "go.exe"), "stub")
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "go-write-receipt", "--dir", tcDir, "--version", "1.27.3", "--sha256", strings.Repeat("d", 64))
	if code != 0 {
		t.Fatalf("go-write-receipt failed: %s", stderr)
	}
	// go-find returns found=false because stub go.exe is not runnable.
	stdout, _, code = runCLI(t, bin, "", nil, "cache", "go-find", "--workspace", ws, "--version", "1.27.3", "--sha256", strings.Repeat("d", 64))
	if code != 0 || decodeJSONMap(t, stdout)["found"] != false {
		t.Fatalf("go-find stub check failed: code=%d stdout=%s", code, stdout)
	}

	// go-import-cache
	legacyRepo := filepath.Join(tmp, "legacy-repo")
	writeFile(t, filepath.Join(legacyRepo, "out", "local-install", "x"), "1")
	writeFile(t, filepath.Join(legacyRepo, "out", "cache", "go-build", "00", "a"), "obj")
	rootsJSON, _ := json.Marshal([]string{legacyRepo})
	stdout, stderr, code = runCLI(t, bin, "", nil, "cache", "go-import-cache", "--workspace", ws, "--target-sub", "go-build", "--legacy-rel", "out/cache/go-build", "--legacy-roots-json", string(rootsJSON), "--label", "Go build cache")
	if code != 0 || decodeJSONMap(t, stdout)["imported"] != true {
		t.Fatalf("go-import-cache failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func TestCLILaunchSubcommands(t *testing.T) {
	bin := buildDevCLI(t)
	tmp := t.TempDir()

	// probe-job (including --target-pid)
	stdout, stderr, code := runCLI(t, bin, "", nil, "launch", "probe-job", "--target-pid", strconv.Itoa(os.Getpid()), "--pid", "0")
	if code != 0 {
		t.Fatalf("probe-job failed: %s", stderr)
	}
	jp := decodeJSONMap(t, stdout)
	if jp["pid_in_current_job"] != "not_in_job" {
		t.Fatalf("expected pid_in_current_job=not_in_job, got %+v", jp)
	}

	// desktop-shell
	stdout, stderr, code = runCLI(t, bin, "", nil, "launch", "desktop-shell")
	if code != 0 {
		t.Fatalf("desktop-shell failed: %s", stderr)
	}
	if _, ok := decodeJSONMap(t, stdout)["available"].(bool); !ok {
		t.Fatalf("expected boolean available field: %s", stdout)
	}

	// resolve-mode
	stdout, stderr, code = runCLI(t, bin, "", nil, "launch", "resolve-mode", "--mode", "Auto", "--in-kill-job=true", "--desktop-shell=true")
	if code != 0 {
		t.Fatalf("resolve-mode failed: %s", stderr)
	}
	rm := decodeJSONMap(t, stdout)
	if rm["mode"] != "detached" || rm["reason"] != "managed_job_detected" {
		t.Fatalf("unexpected resolve-mode output: %+v", rm)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "launch", "resolve-mode", "--mode", "Detached", "--in-kill-job=false", "--desktop-shell=false")
	if code == 0 || !strings.Contains(stderr, "desktop shell is unavailable") {
		t.Fatalf("expected detached failure without desktop shell, code=%d stderr=%q", code, stderr)
	}

	// verify-target
	installDir := filepath.Join(tmp, "install")
	launcher := filepath.Join(installDir, "AsterhandLauncher.exe")
	writeFile(t, launcher, "stub")
	stdout, stderr, code = runCLI(t, bin, "", nil, "launch", "verify-target", "--install-dir", installDir, "--launcher", launcher, "--args", "--quiet --no-browser")
	if code != 0 || decodeJSONMap(t, stdout)["arguments"] != "--quiet --no-browser" {
		t.Fatalf("verify-target failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "launch", "verify-target", "--install-dir", installDir, "--launcher", launcher, "--args", "--bad")
	if code == 0 || !strings.Contains(stderr, "Unsupported detached launcher arguments") {
		t.Fatalf("expected bad args rejected, code=%d stderr=%q", code, stderr)
	}
}

// TestFakeNodeHelper acts as a real local asterhand.exe process when re-executed
// by TestCLILaunchStartEndToEndWindows so we exercise full real Win32 process
// identity verification and HTTP /health + /api/login + /api/info verification.
func TestFakeNodeHelper(t *testing.T) {
	if os.Getenv("ASTERHAND_DEV_FAKE_NODE") != "1" {
		return
	}
	dataDir := os.Getenv("ASTERHAND_DEV_FAKE_DATA")
	nodeID := os.Getenv("ASTERHAND_DEV_FAKE_NODE_ID")
	token := os.Getenv("ASTERHAND_DEV_FAKE_TOKEN")
	digest := os.Getenv("ASTERHAND_DEV_FAKE_DIGEST")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(11)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"node_id": nodeID, "pid": os.Getpid()})
	})
	mux.HandleFunc("/api/login", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["token"] != token {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "valid", Path: "/"})
		_ = json.NewEncoder(w).Encode(map[string]string{"csrf": "csrf-ok"})
	})
	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("sid")
		if err != nil || c.Value != "valid" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"source_sha256": digest})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()

	rtBytes, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "address": ln.Addr().String()})
	_ = os.WriteFile(filepath.Join(dataDir, "runtime.json"), rtBytes, 0o644)
	time.Sleep(15 * time.Second)
	os.Exit(0)
}

func TestCLILaunchStartEndToEndWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only live process verification")
	}
	bin := buildDevCLI(t)
	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "install")
	dataDir := filepath.Join(tmp, "data")
	nodeExe := filepath.Join(installDir, "versions", "v1", "asterhand.exe")
	if err := os.MkdirAll(filepath.Dir(nodeExe), 0o755); err != nil {
		t.Fatal(err)
	}

	// Copy the currently executing test binary as installDir/versions/v1/asterhand.exe
	// so GetRunningNodeContext performs real Win32 OpenProcess + QueryFullProcessImageName checks.
	selfBytes, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatalf("read test binary: %v", err)
	}
	if err := os.WriteFile(nodeExe, selfBytes, 0o755); err != nil {
		t.Fatalf("write fake asterhand.exe: %v", err)
	}

	const (
		nodeID = "live-node-1"
		token  = "live-token-xyz"
		digest = "1111111111111111111111111111111111111111111111111111111111111111"
	)
	writeFile(t, filepath.Join(dataDir, "config.json"), fmt.Sprintf(`{"node_id":%q}`, nodeID))
	writeFile(t, filepath.Join(dataDir, "web-login.token"), token)
	writeCLIManagementHost(t, filepath.Dir(nodeExe), digest)
	instBytes, _ := json.Marshal(map[string]any{"schema": 1, "version": "1.0.0", "data": dataDir, "executable": nodeExe})
	// Write installation.json with UTF-8 BOM (matching PowerShell 5.1 Set-Content -Encoding UTF8) to exercise BOM stripping end-to-end.
	bomInstBytes := append([]byte{0xEF, 0xBB, 0xBF}, instBytes...)
	if err := os.WriteFile(filepath.Join(installDir, "installation.json"), bomInstBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// Verify cache assert-separate rejects a cache overlapping the BOM-recorded custom dataDir even when --data is omitted.
	_, stderrSep, codeSep := runCLI(t, bin, "", nil, "cache", "assert-separate",
		"--workspace", filepath.Join(dataDir, "nested-cache"),
		"--repo", filepath.Join(tmp, "repo-stub"),
		"--install", installDir,
		"--data", "",
	)
	if codeSep == 0 || !strings.Contains(stderrSep, "must be separate") {
		t.Fatalf("expected BOM installation.json overlap rejection, code=%d stderr=%q", codeSep, stderrSep)
	}
	// No-op start.ps1 because we launch the fake node directly and terminate it cleanly in t.Cleanup.
	writeFile(t, filepath.Join(installDir, "start.ps1"), "param([switch]$NoBrowser)\nexit 0\n")

	fakeNode := exec.Command(nodeExe, "-test.run=^TestFakeNodeHelper$")
	fakeNode.Env = append(os.Environ(),
		"ASTERHAND_DEV_FAKE_NODE=1",
		"ASTERHAND_DEV_FAKE_DATA="+dataDir,
		"ASTERHAND_DEV_FAKE_NODE_ID="+nodeID,
		"ASTERHAND_DEV_FAKE_TOKEN="+token,
		"ASTERHAND_DEV_FAKE_DIGEST="+digest,
	)
	if err := fakeNode.Start(); err != nil {
		t.Fatalf("start fake node: %v", err)
	}
	t.Cleanup(func() {
		if fakeNode.Process != nil {
			_ = fakeNode.Process.Kill()
			_, _ = fakeNode.Process.Wait()
		}
	})

	// Matching digest succeeds (also exercising --caller-pid flag parsing).
	stdout, stderr, code := runCLI(t, bin, "", nil, "launch", "start",
		"--install-dir", installDir,
		"--expected-source", digest,
		"--mode", "direct",
		"--caller-pid", strconv.Itoa(os.Getpid()),
		"--no-browser",
		"--timeout-seconds", "10",
	)
	if code != 0 {
		t.Fatalf("launch start matching digest failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	res := decodeJSONMap(t, stdout)
	if res["started"] != true || res["source_sha256"] != digest {
		t.Fatalf("unexpected launch start output: %+v", res)
	}

	// Keep the helper valid for the intended build so we exercise the live
	// /api/info digest check independently of pre-launch verification.
	writeCLIManagementHost(t, filepath.Dir(nodeExe), strings.Repeat("2", 64))
	_, stderr, code = runCLI(t, bin, "", nil, "launch", "start",
		"--install-dir", installDir,
		"--expected-source", strings.Repeat("2", 64),
		"--mode", "direct",
		"--no-browser",
		"--timeout-seconds", "5",
	)
	if code == 0 || !strings.Contains(stderr, "does not match the intended build") {
		t.Fatalf("expected mismatch failure, code=%d stderr=%q", code, stderr)
	}
}

func TestCLIWindowsJunctionAndLegacyGoSubcommands(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only junction CLI tests")
	}
	bin := buildDevCLI(t)
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	outside := filepath.Join(tmp, "outside")
	sentinel := filepath.Join(outside, "keep.txt")
	writeFile(t, sentinel, "must-survive")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	juncDir := filepath.Join(ws, "junc-sub")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", juncDir, outside)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v\n%s", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(juncDir) })

	_, stderr, code := runCLI(t, bin, "", nil, "cache", "check-no-reparse", "--path", filepath.Join(juncDir, "child"))
	if code == 0 || !strings.Contains(stderr, "reparse point") {
		t.Fatalf("check-no-reparse should reject junction: code=%d stderr=%q", code, stderr)
	}
	_, stderr, code = runCLI(t, bin, "", nil, "cache", "remove-tree", "--path", juncDir, "--root", ws)
	if code == 0 || !strings.Contains(stderr, "reparse point") {
		t.Fatalf("remove-tree should refuse junction: code=%d stderr=%q", code, stderr)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "must-survive" {
		t.Fatalf("remove-tree touched junction target: err=%v data=%q", err, string(data))
	}

	// launch verify-target rejects junction installDir.
	writeFile(t, filepath.Join(outside, "AsterhandLauncher.exe"), "stub")
	_, stderr, code = runCLI(t, bin, "", nil, "launch", "verify-target", "--install-dir", juncDir, "--launcher", filepath.Join(juncDir, "AsterhandLauncher.exe"), "--args", "--quiet")
	if code == 0 || !strings.Contains(stderr, "reparse-point installation directory") {
		t.Fatalf("verify-target should reject junction installDir: code=%d stderr=%q", code, stderr)
	}

	// cache go-import-legacy rejects a complete, otherwise-valid candidate go.zip whose SHA-256 does not match.
	// Building a real runnable go/bin/go.exe stub ensures removing the SHA-256 check would cause imported=true and fail this test.
	stubSrcDir := filepath.Join(tmp, "stub-go-src")
	writeFile(t, filepath.Join(stubSrcDir, "main.go"), "package main\nimport \"fmt\"\nfunc main() { fmt.Println(\"go version go1.27.3 windows/amd64\") }\n")
	stubGoExe := filepath.Join(tmp, "stub-go.exe")
	buildStub := exec.Command("go", "build", "-o", stubGoExe, filepath.Join(stubSrcDir, "main.go"))
	if out, err := buildStub.CombinedOutput(); err != nil {
		t.Fatalf("build stub go.exe failed: %v\n%s", err, string(out))
	}
	stubGoBytes, err := os.ReadFile(stubGoExe)
	if err != nil {
		t.Fatal(err)
	}
	badZipPath := filepath.Join(tmp, "out", "local-install", "go-mismatched", "go.zip")
	if err := os.MkdirAll(filepath.Dir(badZipPath), 0o755); err != nil {
		t.Fatal(err)
	}
	zf, err := os.Create(badZipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for name, content := range map[string][]byte{
		"go/VERSION":                            []byte("go1.27.3"),
		"go/bin/go.exe":                         stubGoBytes,
		"go/pkg/tool/windows_amd64/compile.exe": []byte("stub-compile"),
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	rootsJSON, _ := json.Marshal([]string{tmp})
	stdout, stderr, code := runCLI(t, bin, "", nil, "cache", "go-import-legacy",
		"--workspace", ws, "--version", "1.27.3", "--sha256", strings.Repeat("0", 64),
		"--legacy-roots-json", string(rootsJSON))
	if code != 0 || decodeJSONMap(t, stdout)["imported"] != false {
		t.Fatalf("go-import-legacy mismatch check failed: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}
