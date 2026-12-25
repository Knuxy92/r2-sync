package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"storage-cf/internal/config"
)

var setupKeys = []string{
	config.KeyAccessKeyID,
	config.KeySecretAccessKey,
	config.KeyBucketName,
	config.KeyAccountID,
}

func stdinIsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// errMissingConfig marks the non-terminal missing-config exit: the hint
// has already been written to stderr, so main exits without printing again.
var errMissingConfig = errors.New("missing required config keys")

func isMissingConfigError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "missing required config keys:")
}

// resolveStartConfig decides the startup flow from the merged config
// (real environment over .env file). Complete config returns needsSetup
// false. Missing keys return the partial config with needsSetup true on
// a terminal (the TUI shows the setup form); without a terminal the
// English hint is written to out and errMissingConfig is returned so the
// caller exits 1. Any other error (e.g. an unreadable .env file) is
// returned as-is before any hint or TUI. No config values are printed.
func resolveStartConfig(envPath string, isTTY bool, out io.Writer) (*config.Config, bool, error) {
	return resolveStartConfigWithLookup(envPath, isTTY, out, os.LookupEnv)
}

func resolveStartConfigWithLookup(envPath string, isTTY bool, out io.Writer, lookup func(string) (string, bool)) (*config.Config, bool, error) {
	cfg, err := config.LoadWithLookup(envPath, lookup)
	if err == nil {
		return cfg, false, nil
	}
	if !isMissingConfigError(err) {
		return nil, false, err
	}
	partial, err := config.LoadPartialWithLookup(envPath, lookup)
	if err != nil {
		return nil, false, err
	}
	missing := partial.Missing()
	if len(missing) == 0 {
		return partial, false, nil
	}
	if isTTY {
		return partial, true, nil
	}
	writeMissingConfigHint(out, missing)
	return nil, true, fmt.Errorf("%w: %s", errMissingConfig, strings.Join(missing, ", "))
}

// writeMissingConfigHint prints the non-terminal missing-config guidance:
// the missing key names and an empty KEY= example only, never any values.
func writeMissingConfigHint(out io.Writer, missing []string) {
	fmt.Fprintf(out, "R2 is not configured: missing %s\n", strings.Join(missing, ", "))
	fmt.Fprintln(out, "Create a .env file in the current folder (or next to the program) with:")
	for _, key := range setupKeys {
		fmt.Fprintf(out, "%s=\n", key)
	}
	fmt.Fprintln(out, "Or set these variables in your environment, or run storage-cf in a terminal to use the setup screen.")
}
