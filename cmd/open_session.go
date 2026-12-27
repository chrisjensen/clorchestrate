package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chrisjensen/clorchestrate/internal/clilog"
	"github.com/chrisjensen/clorchestrate/internal/config"
	"github.com/chrisjensen/clorchestrate/internal/iterm"
	"github.com/chrisjensen/clorchestrate/internal/remoteexec"
)

// runInCurrentTerminal sets the tab color (if any) then runs the remote
// command in the current terminal, inheriting stdin/stdout/stderr.
// remoteCmd already embeds its own "ssh -t ..." wrapping when a session is
// remote, so this always runs locally.
func runInCurrentTerminal(colorHex, remoteCmd string) error {
	if colorHex != "" {
		iterm.WriteTabColor(os.Stdout, colorHex)
	}
	cmd := remoteexec.RunShell("", remoteCmd)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func detectMode(handle, branch, issue string) (Mode, error) {
	switch {
	case handle == "" && branch == "" && issue == "":
		return ModeBareSession, nil
	case handle != "" && branch == "" && issue == "":
		return ModeHandleSession, nil
	case handle != "" && branch != "" && issue == "":
		return ModeWorktree, nil
	case handle != "" && branch != "" && issue != "":
		return ModeFullTask, nil
	default:
		return 0, fmt.Errorf("invalid argument combination: handle=%q branch=%q issue=%q", handle, branch, issue)
	}
}

// resolveConfigPath expands a bare name (no path separators) to
// ~/.clorchestrate/{name}.toml. Full and relative paths are returned as-is.
func resolveConfigPath(name string) (string, error) {
	if strings.ContainsRune(name, '/') || strings.HasPrefix(name, ".") {
		return name, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve config path: %w", err)
	}
	return filepath.Join(home, ".clorchestrate", name+".toml"), nil
}

// findExistingSession returns the full "PID.name" session ID and its screen
// state (e.g. "Detached", "Attached") for a session matching sessionName.
// When server is "" it queries the local screen; otherwise it queries via SSH.
// Returns "","" if none found or the command fails.
func findExistingSession(server, sessionName string) (id, state string) {
	// grep is just a cheap pre-filter (and may over-match substrings, e.g.
	// "deep" against "deepseek"); matchSessionLine's exact-name check is what
	// actually decides a match, so over-matching here is harmless.
	grepCmd := fmt.Sprintf("screen -ls | grep -F %s", remoteexec.Quote([]string{"." + sessionName}))
	out, err := remoteexec.RunShell(server, grepCmd).Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return "", ""
	}
	return matchSessionLine(string(out), sessionName)
}

// matchSessionLine scans lines of `screen -ls` output (or any subset of
// them) for one whose session name exactly equals sessionName, returning its
// "PID.name" id and state. A substring prefilter (e.g. grep -F) upstream may
// pass through lines for unrelated sessions whose names merely contain
// sessionName as a substring (e.g. "deep" inside "deepseek") — exact
// comparison here is what rejects those.
func matchSessionLine(out, sessionName string) (id, state string) {
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		sessions := parseScreenLs(trimmed)
		if len(sessions) == 0 || sessions[0].name != sessionName {
			continue
		}
		// parseScreenLs strips the PID prefix; rebuild "PID.name" for screen -r/-dr.
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		return fields[0], sessions[0].state
	}
	return "", ""
}

// killSession terminates the named screen session, then reaps dead session
// sockets via `screen -wipe`. Runs locally when server is "".
func killSession(server, sessionID string) error {
	shellCmd := fmt.Sprintf("screen -S %s -X quit 2>/dev/null; screen -wipe >/dev/null 2>&1; true", remoteexec.Quote([]string{sessionID}))
	return remoteexec.RunShell(server, shellCmd).Run()
}

// checkExistingSession finds an existing screen session for this launch (via
// --fresh, killing it first) and reports how to proceed: existingSessID is the
// "PID.name" id to reattach to, or "" when none exists; skip is true when the
// caller must not launch (session exists but is attached — the user must take
// it over explicitly with --fresh). Local sessions (cfg.Server == "") don't
// use screen at all — there's no connection to a local machine to lose, so
// there's nothing to find or reattach to.
func checkExistingSession(cfg *config.Config, fresh bool, sessionName, worktreeBase string) (existingSessID string, skip bool) {
	if cfg.Server == "" {
		return "", false
	}
	// findSession checks sessionName first, then falls back to worktreeBase so
	// that sessions created by `reconnect --restart` (named after the worktree
	// directory) are detected even when the open-style name doesn't match.
	findSession := func() (id, state string) {
		id, state = findExistingSession(cfg.Server, sessionName)
		if id == "" && worktreeBase != sessionName {
			id, state = findExistingSession(cfg.Server, worktreeBase)
		}
		return
	}

	if fresh {
		if id, _ := findSession(); id != "" {
			clilog.Printf(os.Stderr, "--fresh: killing existing screen session %s (%s)\n", sessionName, id)
			if err := killSession(cfg.Server, id); err != nil {
				clilog.Printf(os.Stderr, "  warning: kill failed: %v\n", err)
			}
		}
	}
	id, state := findSession()
	if id != "" && state != "Detached" {
		clilog.Printf(os.Stderr, "screen session %s exists but is %s — skipping (use --fresh to take over)\n", sessionName, state)
		return "", true
	}
	if id != "" {
		clilog.Printf(os.Stderr, "screen session %s exists and is Detached (%s) — reattaching (re-run with --fresh to start over)\n", sessionName, id)
	}
	return id, false
}

// screenShellCmd returns the command run inside screen's login shell: either
// a bare login shell, or launchCmd followed by one, so callers that need to
// run something before handing control to the interactive shell (cd into a
// worktree, launch claude) can do so without a separate typed-in followup
// step.
func screenShellCmd(launchCmd string) string {
	if launchCmd == "" {
		return "bash -l"
	}
	return fmt.Sprintf("bash -c '%s && exec bash -l'", launchCmd)
}
