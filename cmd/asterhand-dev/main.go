// Command asterhand-dev provides pure-Go developer and local-installation helpers
// for shared build caches, Go toolchain verification, and Windows detached launch.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: asterhand-dev <cache|launch|version> [subcommand] [flags]")
		return 2
	}
	var err error
	switch args[0] {
	case "cache":
		err = runCache(args[1:], stdin, stdout, stderr)
	case "launch":
		err = runLaunch(args[1:], stdout, stderr)
	case "version":
		err = writeJSON(stdout, map[string]string{
			"version":       buildinfo.Version,
			"source_sha256": buildinfo.SourceDigest,
		})
	default:
		fmt.Fprintf(stderr, "unknown command %q; expected cache, launch, or version\n", args[0])
		return 2
	}
	if err != nil {
		var usageErr *usageError
		if errors.As(err, &usageErr) {
			fmt.Fprintln(stderr, usageErr.Error())
			return 2
		}
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	return 0
}

type usageError struct {
	msg string
}

func (e *usageError) Error() string { return e.msg }

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) (map[string]bool, error) {
	if err := fs.Parse(args); err != nil {
		return nil, &usageError{msg: err.Error()}
	}
	if fs.NArg() > 0 {
		return nil, &usageError{msg: fmt.Sprintf("unexpected positional arguments: %v", fs.Args())}
	}
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	return visited, nil
}

func requireNonEmpty(flagName, value string) error {
	if value == "" {
		return &usageError{msg: fmt.Sprintf("missing required flag --%s", flagName)}
	}
	return nil
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}
