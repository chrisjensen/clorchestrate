package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chrisjensen/clorchestrate/internal/clilog"
	"github.com/chrisjensen/clorchestrate/internal/config"
	"github.com/chrisjensen/clorchestrate/internal/iterm"
	"github.com/chrisjensen/clorchestrate/internal/sync"
	"github.com/chrisjensen/clorchestrate/internal/taskfile"
	"github.com/chrisjensen/clorchestrate/scripts"
	"github.com/spf13/cobra"
)

type Mode int

const (
	ModeBareSession   Mode = iota + 1 // no handle/branch — plain ssh
	ModeHandleSession                 // handle only — screen session at default dir
	ModeWorktree                      // handle+branch, no issue — worktree + claude
	ModeFullTask                      // handle+branch+issue — full task
)

type openOptions struct {
	issue          string
	prNum          string // non-empty for a PR-ref batch task; see worktreeNameKey
	extraContext   string
	pkg            string
	openTab        bool
	fresh          bool
	noClaude       bool   // open the screen session in the worktree but don't launch claude
	benchmarkLabel string // non-empty when opening one variant of a benchmark run
	commandLabel   string // non-empty when a task selects a specific [[command]] via 'command:'

	// Pool coordination (multi-session benchmark runs). role is set for pool
	// sessions. Workers run in <runDir>/<benchmarkLabel>, prompted with their
	// task body plus an instruction to use the pool-worker skill; the
	// coordinator runs in runDir itself and is prompted with the requirements
	// to review against plus an instruction to use the pool-coordinate skill
	// with <coordinatorBase>. See the pool-worker / pool-coordinate
	// skills.
	poolRole        poolRole
	runDir          string
	coordinatorBase string
}

// poolRole is a session's role in a pool run; the empty value means not a pool
// session.
type poolRole string

const (
	poolRoleWorker      poolRole = "worker"
	poolRoleCoordinator poolRole = "coordinator"
)

// openSessionPlan is the derived identity of one session launch, shared by
// openRun's phase helpers: the screen session name, the tab-color run key,
// the /tmp/task-<slug>.* file slug, and the worktree directory (plus its
// basename) the session lives in.
type openSessionPlan struct {
	sessionName    string
	colorKey       string
	slug           string
	worktreeDir    string
	worktreeBase   string
	existingSessID string // filled in by checkExistingSession
	wrotePrompt    bool   // filled in by runSessionSetup
}

// buildSessionName returns the screen session name for a session identified
// by configID, handle, and normalized issue number. A pool's workers and
// their coordinator must derive the same base name (same configID, handle,
// pkg, and issueNum) before the trailing _<label>/_coordinator suffix —
// reconnect.go's runKeyAndLabel strips that suffix back off to group their
// tabs together.
// maxSessionNameLen keeps session names within GNU screen's -S name limit
// (~80 chars) — a long issue title otherwise overflows it and `screen -S`
// fails with "session name too long".
const maxSessionNameLen = 80

func buildSessionName(configID, handle, issueNum string, opts openOptions) string {
	prefix := configID
	if opts.pkg != "" {
		prefix = opts.pkg
	}
	var suffix strings.Builder
	if issueNum != "" {
		suffix.WriteString("_" + issueNum)
	}
	if opts.prNum != "" {
		suffix.WriteString("_pr" + opts.prNum)
	}
	if opts.benchmarkLabel != "" {
		suffix.WriteString("_" + opts.benchmarkLabel)
	}
	if opts.poolRole == poolRoleCoordinator {
		suffix.WriteString("_coordinator")
	}

	// Truncate the handle, not configID/pkg or the suffix, so pool
	// workers/coordinator sharing a handle still derive the same base name.
	budget := maxSessionNameLen - len(prefix) - 1 - suffix.Len()
	truncatedHandle := handle
	if budget > 0 && len(handle) > budget {
		truncatedHandle = strings.TrimRight(handle[:budget], "-")
	}
	return prefix + "_" + truncatedHandle + suffix.String()
}

// resolveSessionTabColor picks the tab color for a session: RunGroupColor
// keyed by the run's task-dir identity (plan.colorKey) for any
// labeled/benchmark run (pool or single-label), falling back to the
// per-config ResolveTabColor for plain sessions — unless the config
// explicitly overrides iterm_tab_color, which always wins.
func resolveSessionTabColor(cfg *config.Config, configPath, colorKey string) string {
	if cfg.ITermTabColor == "" && colorKey != "" {
		return config.RunGroupColor(colorKey)
	}
	return config.ResolveTabColor(cfg.ITermTabColor, configPath)
}

// planSession derives a session's identity: its screen session name, tab
// color key, temp-file slug, and worktree directory.
func planSession(cfg *config.Config, configID, handle, branch, issueNum string, opts openOptions) openSessionPlan {
	sessionName := buildSessionName(configID, handle, issueNum, opts)

	// Temp setup files (task conf, prompt, task.md) are keyed by a per-session
	// slug, not just the handle: pool/benchmark sessions share a handle but need
	// distinct prompt files, since the tab followup cat's the prompt file
	// asynchronously and would otherwise read a sibling session's prompt.
	slug := handle
	if opts.benchmarkLabel != "" {
		slug += "-" + opts.benchmarkLabel
	}
	if opts.poolRole == poolRoleCoordinator {
		slug += "-coordinator"
	}

	// worktreeDir is needed both for session detection (--restart sessions are
	// named after the worktree basename) and later for buildRemoteCmd. In pool
	// mode a worker lives in <runDir>/<label> and the coordinator runs in the
	// run dir itself (no worktree of its own).
	worktreeDir := worktreePath(cfg.RemoteRepo, worktreeNameKey(branch, opts.prNum), cfg.WorktreePrefix)
	switch opts.poolRole {
	case poolRoleWorker:
		worktreeDir = filepath.Join(opts.runDir, opts.benchmarkLabel)
	case poolRoleCoordinator:
		worktreeDir = opts.runDir
	}
	worktreeBase := filepath.Base(worktreeDir)

	// colorKey is the run's task-dir identity — the same string reconnect
	// --restart recovers as a worktree's taskKey — so a run keeps one
	// RunGroupColor across launch, reconnect, and restart. Plain sessions
	// have no colorKey and use the per-config color.
	colorKey := ""
	switch {
	case opts.runDir != "":
		colorKey = filepath.Base(opts.runDir)
	case opts.benchmarkLabel != "":
		colorKey = taskKeyOf(worktreeBase, opts.benchmarkLabel)
	}
	return openSessionPlan{
		sessionName:  sessionName,
		colorKey:     colorKey,
		slug:         slug,
		worktreeDir:  worktreeDir,
		worktreeBase: worktreeBase,
	}
}

func NewOpenCmd() *cobra.Command {
	var opts openOptions
	var benchmark string
	cmd := &cobra.Command{
		Use:   "open <config> [handle] [branch]",
		Short: "launch a Claude session",
		Long: `Launch a session on a remote server or locally.

  clorchestrate open <config>                                               bare ssh session
  clorchestrate open <config> <handle>                                      screen session at default dir
  clorchestrate open <config> <handle> <branch>                             worktree + claude
  clorchestrate open <config> <handle> <branch> --issue <N|url> [flags]    full task

Without --tab the SSH command runs in the current terminal. Tab color (if
DISPATCH_ITERM_TAB_COLOR is set) is applied via escape sequences in both modes.`,
		Args:              cobra.RangeArgs(1, 3),
		ValidArgsFunction: completeConfigPaths,
		RunE: func(cmd *cobra.Command, args []string) error {
			var handle, branch string
			if len(args) >= 2 {
				handle = strings.ReplaceAll(args[1], " ", "-")
			}
			if len(args) >= 3 {
				branch = args[2]
			}
			if benchmark != "" {
				// Resolve and validate all labels before any setup work.
				configPath, err := resolveConfigPath(args[0])
				if err != nil {
					return err
				}
				baseCfg, err := config.Parse(configPath)
				if err != nil {
					return err
				}
				resolvedCfg, err := baseCfg.ResolvePackage(opts.pkg)
				if err != nil {
					return err
				}
				var labels []string
				for _, raw := range strings.Split(benchmark, ",") {
					raw = strings.TrimSpace(raw)
					if raw == "" {
						continue
					}
					resolved, err := resolvedCfg.ResolveCommand(raw)
					if err != nil {
						return err
					}
					labels = append(labels, resolved.Label)
				}
				resolveBranch := func(label string) (string, error) {
					if branch == "" {
						return "", nil
					}
					return branch + "-" + label, nil
				}
				return launchLabelSet(configPath, handle, branch, "", resolvedCfg, labels, opts, resolveBranch)
			}
			return openRun(args[0], handle, branch, opts)
		},
	}
	cmd.Flags().StringVar(&opts.issue, "issue", "", "issue ref (number, #NNN, org/repo#NNN, or URL)")
	cmd.Flags().StringVar(&opts.extraContext, "extra-context", "", "extra context for planning prompt")
	cmd.Flags().StringVar(&opts.pkg, "package", "", "package name to resolve repo/setup overrides from config")
	cmd.Flags().BoolVar(&opts.openTab, "tab", false, "open a new iTerm2 tab instead of running in current terminal")
	cmd.Flags().BoolVar(&opts.fresh, "fresh", false, "kill any existing matching screen session before launching")
	cmd.Flags().StringVar(&benchmark, "benchmark", "", "comma-separated command labels; opens one session per label with branch/dir suffixed by label")
	return cmd
}

// loadOpenConfig resolves the config path, parses it, applies any package
// overrides, rejects unimplemented dispatch modes, and derives the config ID
// used for default session names.
func loadOpenConfig(rawConfigPath, pkg string) (*config.Config, string, string, error) {
	configPath, err := resolveConfigPath(rawConfigPath)
	if err != nil {
		return nil, "", "", err
	}
	baseCfg, err := config.Parse(configPath)
	if err != nil {
		return nil, "", "", err
	}
	cfg, err := baseCfg.ResolvePackage(pkg)
	if err != nil {
		return nil, "", "", err
	}
	if cfg.DispatchMode != "" && cfg.DispatchMode != "ssh" {
		return nil, "", "", fmt.Errorf("dispatch mode %q not yet implemented (only ssh supported)", cfg.DispatchMode)
	}
	configID, err := config.ConfigID(configPath)
	if err != nil {
		return nil, "", "", err
	}
	return cfg, configPath, configID, nil
}

func openRun(rawConfigPath, handle, branch string, opts openOptions) error {
	if _, err := NewSafeName("handle", handle); err != nil {
		return err
	}
	if _, err := NewSafeName("branch", branch); err != nil {
		return err
	}

	cfg, configPath, configID, err := loadOpenConfig(rawConfigPath, opts.pkg)
	if err != nil {
		return err
	}

	issueNum := ""
	if opts.issue != "" {
		n, err := taskfile.NormalizeIssueArg(opts.issue)
		if err != nil {
			return err
		}
		issueNum = n
	}

	// The coordinator has no branch/worktree of its own; run it as a worktree-style
	// session whose working directory is the run dir. It keeps the run's issue
	// number (so its session name shares its workers' base for reconnect
	// grouping) even though it has no branch, so it must skip detectMode's argument
	// validation, which would otherwise reject issue-without-branch.
	var mode Mode
	if opts.poolRole == poolRoleCoordinator {
		mode = ModeWorktree
	} else {
		mode, err = detectMode(handle, branch, issueNum)
		if err != nil {
			return err
		}
	}

	plan := planSession(cfg, configID, handle, branch, issueNum, opts)

	if mode == ModeFullTask || mode == ModeWorktree {
		var skip bool
		plan.existingSessID, skip = checkExistingSession(cfg, opts.fresh, plan.sessionName, plan.worktreeBase)
		if skip {
			return nil
		}
	}

	if (mode == ModeFullTask || mode == ModeWorktree) && plan.existingSessID == "" {
		if err := runSessionSetup(cfg, mode, opts, handle, branch, issueNum, &plan); err != nil {
			return err
		}
	}

	claudeCmd, err := resolveClaudeCmd(cfg, opts)
	if err != nil {
		return err
	}

	return launchSession(cfg, configPath, handle, opts, plan, mode, claudeCmd)
}

// launchSession builds the launch commands and dispatches the session to an
// iTerm tab or the current terminal.
func launchSession(cfg *config.Config, configPath, handle string, opts openOptions, plan openSessionPlan, mode Mode, claudeCmd string) error {
	// Pool sessions launch a skill invocation as the first prompt and must not
	// start in plan mode — the worker writes PLAN.md and later implements, both
	// of which plan mode would block.
	forcePlan := opts.poolRole == ""
	followup := buildFollowupCmd(mode, plan.slug, plan.worktreeDir, plan.existingSessID, opts.noClaude, plan.wrotePrompt, forcePlan, claudeCmd, plan.sessionName)

	tabColor := resolveSessionTabColor(cfg, configPath, plan.colorKey)
	if opts.openTab {
		// The tab's AppleScript types followup in after the screen session is
		// up, so screen itself only needs to cd when there's no followup to
		// type (noClaude).
		launchCmd := ""
		if opts.noClaude {
			launchCmd = "cd " + plan.worktreeDir
		}
		remoteCmd := buildRemoteCmd(cfg, mode, handle, plan.sessionName, plan.existingSessID, plan.worktreeDir, launchCmd)
		return iterm.OpenTab(iterm.TabOptions{
			TabColorHex: tabColor,
			RemoteCmd:   remoteCmd,
			FollowupCmd: followup,
			LocalMode:   cfg.Server == "",
		})
	}
	// The current terminal has no AppleScript-typed followup step, so the
	// launch command (cd + claude, or just cd for noClaude) must be embedded
	// directly in what screen runs.
	launchCmd := followup
	if launchCmd == "" && opts.noClaude {
		launchCmd = "cd " + plan.worktreeDir
	}
	remoteCmd := buildRemoteCmd(cfg, mode, handle, plan.sessionName, plan.existingSessID, plan.worktreeDir, launchCmd)
	return runInCurrentTerminal(tabColor, remoteCmd)
}

// completeConfigPaths returns bare config names from ~/.clorchestrate/ for the first positional arg.
func completeConfigPaths(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	entries, err := os.ReadDir(filepath.Join(home, ".clorchestrate"))
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".toml") {
			names = append(names, strings.TrimSuffix(e.Name(), ".toml"))
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

// syncedServers tracks which servers have already had their scripts verified
// up to date in this process, so a batch run with many sessions only pays
// the sync round-trip once per server instead of once per session.
var syncedServers = map[string]bool{}

func syncServerScripts(server string) error {
	if syncedServers[server] {
		return nil
	}
	all := scripts.All()
	specs := make([]sync.Script, len(all))
	for i, s := range all {
		specs[i] = sync.Script{Name: s.Name, Content: s.Content, Dir: s.Dir}
	}
	if err := sync.SyncScripts(server, specs, sync.DefaultRunner, func(format string, a ...any) {
		clilog.Printf(os.Stderr, format, a...)
	}); err != nil {
		return err
	}
	syncedServers[server] = true
	return nil
}
