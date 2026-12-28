package main

import (
	"fmt"
	"io"
	"time"

	"github.com/jackgan90/Asterhand/internal/devtool"
)

func runLaunch(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return &usageError{msg: "usage: asterhand-dev launch <probe-job|desktop-shell|resolve-mode|verify-target|start> [flags]"}
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "probe-job":
		return runLaunchProbeJob(rest, stdout, stderr)
	case "desktop-shell":
		return runLaunchDesktopShell(rest, stdout, stderr)
	case "resolve-mode":
		return runLaunchResolveMode(rest, stdout, stderr)
	case "verify-target":
		return runLaunchVerifyTarget(rest, stdout, stderr)
	case "start":
		return runLaunchStart(rest, stdout, stderr)
	default:
		return &usageError{msg: fmt.Sprintf("unknown launch subcommand %q", sub)}
	}
}

func runLaunchProbeJob(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("launch probe-job", stderr)
	pid := fs.Int("pid", 0, "optional process ID to check against current Job Object")
	targetPID := fs.Int("target-pid", 0, "optional target process ID whose Job membership to inspect (defaults to current process)")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	return writeJSON(stdout, devtool.ProbeJob(*targetPID, *pid))
}

func runLaunchDesktopShell(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("launch desktop-shell", stderr)
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	return writeJSON(stdout, devtool.DesktopShellResult{
		Available: devtool.ProbeDesktopShell(),
	})
}

func runLaunchResolveMode(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("launch resolve-mode", stderr)
	mode := fs.String("mode", "", "requested mode: Auto, Direct, or Detached")
	inKillJob := fs.Bool("in-kill-job", false, "whether caller has kill-on-close Job risk")
	desktopShell := fs.Bool("desktop-shell", false, "whether interactive Explorer desktop shell is available")
	inAnyJob := fs.Bool("in-any-job", false, "whether caller is in any Job Object")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("mode", *mode); err != nil {
		return err
	}
	plan, err := devtool.ResolveLaunchMode(*mode, *inKillJob, *desktopShell, *inAnyJob)
	if err != nil {
		return err
	}
	return writeJSON(stdout, plan)
}

func runLaunchVerifyTarget(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("launch verify-target", stderr)
	installDir := fs.String("install-dir", "", "installation directory")
	launcher := fs.String("launcher", "", "launcher executable path")
	launchArgs := fs.String("args", "", "launcher arguments")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireNonEmpty("install-dir", *installDir); err != nil {
		return err
	}
	if err := requireNonEmpty("launcher", *launcher); err != nil {
		return err
	}
	target, err := devtool.VerifyDetachedLauncherTarget(*installDir, *launcher, *launchArgs)
	if err != nil {
		return err
	}
	return writeJSON(stdout, target)
}

func runLaunchStart(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("launch start", stderr)
	installDir := fs.String("install-dir", "", "installation directory")
	expectedSource := fs.String("expected-source", "", "expected running node source_sha256 digest")
	mode := fs.String("mode", "detached", "launch mode: direct or detached")
	autoSelected := fs.Bool("auto-selected", false, "detached mode was selected automatically by install-local")
	noBrowser := fs.Bool("no-browser", false, "pass --no-browser / -NoBrowser")
	callerPID := fs.Int("caller-pid", 0, "optional caller process ID for Job detachment verification")
	callerInJob := fs.Bool("caller-in-job", false, "optional explicit indicator that the caller runs in a Job Object")
	timeoutSeconds := fs.Int("timeout-seconds", 45, "startup verification timeout in seconds")
	visited, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if err := requireNonEmpty("install-dir", *installDir); err != nil {
		return err
	}
	if err := requireNonEmpty("expected-source", *expectedSource); err != nil {
		return err
	}
	res, err := devtool.StartInstalledNode(devtool.StartOptions{
		InstallDir:           *installDir,
		ExpectedSourceDigest: *expectedSource,
		LaunchMode:           *mode,
		AutoSelected:         *autoSelected,
		NoBrowser:            *noBrowser,
		CallerPID:            *callerPID,
		CallerInJob:          *callerInJob,
		CallerInJobKnown:     visited["caller-in-job"],
		Timeout:              time.Duration(*timeoutSeconds) * time.Second,
	})
	if err != nil {
		return err
	}
	return writeJSON(stdout, res)
}
