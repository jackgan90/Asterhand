package workers

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func (a *AntigravityAdapter) ProbeModels(ctx context.Context, spec ModelProbeSpec) (catalog HarnessModelCatalog, err error) {
	if strings.TrimSpace(spec.Executable) == "" {
		return HarnessModelCatalog{}, errors.New("antigravity executable not found")
	}
	if isAntigravityGUIExecutable(spec.Executable) {
		return HarnessModelCatalog{}, errors.New("Antigravity model catalog requires the official agy CLI executable, not the desktop Antigravity.exe app")
	}
	dir, err := createIsolatedProbeDir("asterhand-agy-probe-")
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	defer removeTempDirWithRetry(dir)

	proc, err := a.spawnProbeProcess(spec, []string{"models"}, dir)
	if err != nil {
		return HarnessModelCatalog{}, err
	}
	stopWatch := context.AfterFunc(ctx, func() { _ = proc.Kill() })
	defer stopWatch()
	defer func() {
		if stopErr := proc.Kill(); stopErr != nil {
			catalog, err = HarnessModelCatalog{}, errors.Join(err, stopErr)
		}
	}()
	_ = proc.Stdin().Close()

	stderr := newTailBuffer(4096)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderr, proc.Stderr())
	}()

	const maxOutput = 1 << 20
	out, readErr := io.ReadAll(io.LimitReader(proc.Stdout(), maxOutput+1))
	if ctx.Err() != nil {
		return HarnessModelCatalog{}, ctx.Err()
	}
	if readErr != nil || len(out) > maxOutput {
		return HarnessModelCatalog{}, errors.New("invalid agy models output")
	}

	select {
	case <-ctx.Done():
		return HarnessModelCatalog{}, ctx.Err()
	case <-proc.Done():
	}
	select {
	case <-ctx.Done():
		return HarnessModelCatalog{}, ctx.Err()
	case <-stderrDone:
	case <-time.After(250 * time.Millisecond):
	}

	if ec, ok := proc.(interface{ ExitCode() (uint32, bool) }); ok {
		exitCode, known := ec.ExitCode()
		if !known {
			return HarnessModelCatalog{}, errors.New("could not confirm agy models exit status")
		}
		if exitCode != 0 {
			return antigravityModelProbeFailure(stderr.String() + "\n" + string(out))
		}
	} else if len(strings.TrimSpace(string(out))) == 0 && strings.TrimSpace(stderr.String()) != "" {
		return antigravityModelProbeFailure(stderr.String())
	}
	return parseAntigravityModelList(string(out))
}

func (a *AntigravityAdapter) spawnProbeProcess(spec ModelProbeSpec, args []string, workdir string) (workerProcess, error) {
	if spec.AdmitResume != nil {
		fn := a.spawnAdmit
		if fn == nil {
			fn = defaultSpawnWorkerProcessWithAdmit
		}
		return fn(spec.Executable, args, workdir, agyWorkerEnv(), spec.AdmitResume)
	}
	fn := a.spawn
	if fn == nil {
		fn = defaultSpawnWorkerProcess
	}
	return fn(spec.Executable, args, workdir, agyWorkerEnv())
}

func antigravityModelProbeFailure(output string) (HarnessModelCatalog, error) {
	diagnostic := strings.ToLower(output)
	// agy may also print "not logged in" when an unreachable endpoint
	// prevents it from checking the native login.
	for _, networkError := range []string{"dial tcp", "connection refused", "connection reset", "timed out", "no such host"} {
		if strings.Contains(diagnostic, networkError) {
			return HarnessModelCatalog{}, errors.New("agy models could not reach the service")
		}
	}
	if strings.Contains(diagnostic, "not logged in") || strings.Contains(diagnostic, "authentication required") {
		return HarnessModelCatalog{
			HarnessID: harnesses.HarnessAntigravity, Status: "login_required", MayBeIncomplete: true,
			Models: []HarnessModelInfo{}, Message: "Antigravity CLI requires sign-in.",
			NextStep: "Sign in using the official agy CLI, then refresh harnesses_models.",
		}, nil
	}
	return HarnessModelCatalog{}, errors.New("agy models exited unsuccessfully")
}

func parseAntigravityModelList(output string) (HarnessModelCatalog, error) {
	catalog := HarnessModelCatalog{
		HarnessID: harnesses.HarnessAntigravity, Status: "ready", Source: "live_probe", MayBeIncomplete: true,
		NextStep: "Use a listed model ID or omit model to inherit the native default. Reasoning effort options are reported by the active ACP session.",
	}
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		id, displayName, ok := strings.Cut(line, "\t")
		if !ok || id == "" || strings.ContainsFunc(id, unicode.IsSpace) || strings.TrimSpace(displayName) == "" ||
			strings.ContainsFunc(id+displayName, unicode.IsControl) || !utf8.ValidString(line) {
			return HarnessModelCatalog{}, errors.New("unrecognized agy models row")
		}
		catalog.TotalModels++
		if len(catalog.Models) < maxModelProbeItems {
			catalog.Models = append(catalog.Models, HarnessModelInfo{ID: id, DisplayName: displayName})
		} else {
			catalog.UpstreamTruncated = true
		}
	}
	if len(catalog.Models) == 0 {
		return HarnessModelCatalog{}, errors.New("agy models returned an empty list")
	}
	return catalog, nil
}
