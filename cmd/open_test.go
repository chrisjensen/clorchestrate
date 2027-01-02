package cmd

import (
	"os"
	"strings"
	"testing"

	"github.com/chrisjensen/clorchestrate/internal/config"
	"github.com/chrisjensen/clorchestrate/prompts"
)

func TestDetectMode(t *testing.T) {
	cases := []struct {
		name    string
		handle  string
		branch  string
		issue   string
		want    Mode
		wantErr bool
	}{
		{"bare", "", "", "", ModeBareSession, false},
		{"worktree", "h", "b", "", ModeWorktree, false},
		{"full", "h", "b", "42", ModeFullTask, false},
		{"handle only", "h", "", "", ModeHandleSession, false},
		{"invalid issue only", "", "", "42", 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := detectMode(c.handle, c.branch, c.issue)
			if (err != nil) != c.wantErr {
				t.Errorf("err = %v, wantErr=%v", err, c.wantErr)
			}
			if !c.wantErr && m != c.want {
				t.Errorf("got %v, want %v", m, c.want)
			}
		})
	}
}

func TestBuildSessionName_TruncatesLongHandle(t *testing.T) {
	handle := strings.Repeat("a-very-long-issue-title-slug-", 5) // 150 chars
	got := buildSessionName("cosmic", handle, "11697", openOptions{poolRole: poolRoleCoordinator})
	if len(got) > maxSessionNameLen {
		t.Fatalf("session name %q is %d chars, want <= %d", got, len(got), maxSessionNameLen)
	}
	if !strings.HasSuffix(got, "_11697_coordinator") {
		t.Fatalf("session name %q lost its issue/coordinator suffix", got)
	}
}

func TestResolveSessionTabColor(t *testing.T) {
	t.Run("plain session matches ResolveTabColor", func(t *testing.T) {
		cfg := &config.Config{}
		got := resolveSessionTabColor(cfg, "myconfig.toml", "")
		want := config.ResolveTabColor(cfg.ITermTabColor, "myconfig.toml")
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("labeled runs get RunGroupColor keyed by task dir", func(t *testing.T) {
		cfg := &config.Config{}
		got := resolveSessionTabColor(cfg, "myconfig.toml", "myrepo-task-a")
		if got != config.RunGroupColor("myrepo-task-a") {
			t.Errorf("got %q, want RunGroupColor(myrepo-task-a) %q", got, config.RunGroupColor("myrepo-task-a"))
		}
	})

	t.Run("explicit iterm_tab_color override wins even with a colorKey", func(t *testing.T) {
		cfg := &config.Config{ITermTabColor: "#123456"}
		got := resolveSessionTabColor(cfg, "myconfig.toml", "myrepo-task-a")
		if got != "#123456" {
			t.Errorf("got %q, want override %q", got, "#123456")
		}
	})
}

// TestPlanSession_PoolColorKeyMatchesRestart pins the launch-time tab color
// key to the key reconnect --restart recovers from the directory layout
// (restartTarget.runKey): both must hash to the same RunGroupColor, or a pool
// changes color between batch launch and restart. The coordinator shares its
// workers' key even though it has no worktree of its own.
func TestPlanSession_PoolColorKeyMatchesRestart(t *testing.T) {
	cfg := abZaiConfig()
	cfg.RemoteRepo = "/repo/myrepo"
	runDir := "/repo/myrepo-feature"

	worker := planSession(cfg, "cfg", "myhandle", "feature-zai", "42",
		openOptions{issue: "42", benchmarkLabel: "zai", poolRole: poolRoleWorker, runDir: runDir})
	coord := planSession(cfg, "cfg", "myhandle", "", "42",
		openOptions{issue: "42", poolRole: poolRoleCoordinator, runDir: runDir})

	if worker.colorKey != coord.colorKey {
		t.Errorf("coordinator colorKey %q != worker colorKey %q — coordinator would get a different tab color", coord.colorKey, worker.colorKey)
	}
	if !strings.HasSuffix(coord.sessionName, "_coordinator") {
		t.Errorf("coordinator session name %q should end with _coordinator", coord.sessionName)
	}

	discovered := []discoveredWorktree{
		{dir: runDir + "/zai", taskKey: "myrepo-feature", runDir: runDir},
	}
	candidates := planRestartCandidates(cfg, configLabels(cfg), []string{runDir}, discovered)
	if got := candidates[runDir+"/zai"].runKey; got != worker.colorKey {
		t.Errorf("restart runKey %q != launch colorKey %q — pool would change color on restart", got, worker.colorKey)
	}
}

func TestBuildRemoteCmd_FullTaskFresh(t *testing.T) {
	cfg := &config.Config{Server: "myserver"}
	got := buildRemoteCmd(cfg, ModeFullTask, "my-handle", "mycon_my-handle", "", "~/src/extractor-branch-x", "")
	if !strings.Contains(got, "ssh -t myserver") {
		t.Errorf("missing ssh -t: %s", got)
	}
	if !strings.Contains(got, "screen -S mycon_my-handle bash -l") {
		t.Errorf("expected plain screen+bash -l: %s", got)
	}
	if strings.Contains(got, "start-task.sh") {
		t.Errorf("should not reference start-task.sh: %s", got)
	}
}

func TestBuildRemoteCmd_FullTaskReattach(t *testing.T) {
	cfg := &config.Config{Server: "myserver"}
	got := buildRemoteCmd(cfg, ModeFullTask, "my-handle", "mycon_my-handle", "12345.mycon_my-handle", "~/src/extractor-branch-x", "")
	if !strings.Contains(got, "screen -r 12345.mycon_my-handle") {
		t.Errorf("expected screen -r for reattach: %s", got)
	}
	if strings.Contains(got, "screen -dr") {
		t.Errorf("reattach should not force-detach with -dr: %s", got)
	}
}

func TestBuildRemoteCmd_BareSession(t *testing.T) {
	cfg := &config.Config{Server: "myserver", RemoteRepo: "~/src/repo"}
	got := buildRemoteCmd(cfg, ModeBareSession, "", "", "", "", "")
	if !strings.Contains(got, "cd ~/src/repo") {
		t.Errorf("missing cd: %s", got)
	}
	if strings.Contains(got, "screen") {
		t.Errorf("bare session should not use screen: %s", got)
	}
}

func TestBuildRemoteCmd_HandleSession(t *testing.T) {
	cfg := &config.Config{Server: "myserver", RemoteRepo: "~/src/repo"}
	got := buildRemoteCmd(cfg, ModeHandleSession, "my-handle", "mycon_my-handle", "", "", "")
	if !strings.Contains(got, "ssh -t myserver") {
		t.Errorf("missing ssh -t: %s", got)
	}
	if !strings.Contains(got, "screen -S mycon_my-handle") {
		t.Errorf("missing screen -S with config prefix: %s", got)
	}
	if !strings.Contains(got, "cd ~/src/repo") {
		t.Errorf("missing cd to remote repo: %s", got)
	}
}

func TestBuildRemoteCmd_NoClaude(t *testing.T) {
	wd := "~/src/extractor-branch-x"
	cases := []struct {
		name string
		mode Mode
	}{
		{"ModeFullTask", ModeFullTask},
		{"ModeWorktree", ModeWorktree},
	}
	for _, c := range cases {
		t.Run("remote/"+c.name, func(t *testing.T) {
			cfg := &config.Config{Server: "myserver"}
			got := buildRemoteCmd(cfg, c.mode, "h", "mycon_h", "", wd, "cd "+wd)
			want := `ssh -t myserver "screen -S mycon_h bash -c 'cd ~/src/extractor-branch-x && exec bash -l'"`
			if got != want {
				t.Errorf("got %q\nwant %q", got, want)
			}
		})
		t.Run("local/"+c.name, func(t *testing.T) {
			cfg := &config.Config{Server: ""}
			got := buildRemoteCmd(cfg, c.mode, "h", "mycon_h", "", wd, "cd "+wd)
			want := "bash -c 'cd ~/src/extractor-branch-x && exec bash -l'"
			if got != want {
				t.Errorf("got %q\nwant %q", got, want)
			}
		})
	}

	// Reattach still wins over noClaude — an existing detached session
	// already has whatever state the user wants to resume.
	t.Run("reattach overrides noClaude", func(t *testing.T) {
		cfg := &config.Config{Server: "myserver"}
		got := buildRemoteCmd(cfg, ModeFullTask, "h", "mycon_h", "999.mycon_h", wd, "cd "+wd)
		if !strings.Contains(got, "screen -r 999.mycon_h") {
			t.Errorf("expected screen -r for reattach: %s", got)
		}
	})
}

// TestBuildRemoteCmd_LaunchCmdWithPromptSubstitution guards against
// regressing the current-terminal (no --tab) launch: the followup command
// embeds a "$(cat ...)" prompt substitution, which must reach the remote
// bash -c unevaluated by any shell along the way (ssh -t's local sh -c, and
// the remote's own shell) so it only runs once, on the remote host.
func TestBuildRemoteCmd_LaunchCmdWithPromptSubstitution(t *testing.T) {
	wd := "~/src/extractor-branch-x"
	launchCmd := `cd ` + wd + ` && headclaude --permission-mode plan "$(cat /tmp/task-h.prompt.md)"`

	cfg := &config.Config{Server: "myserver"}
	got := buildRemoteCmd(cfg, ModeFullTask, "h", "mycon_h", "", wd, launchCmd)
	want := `ssh -t myserver "screen -S mycon_h bash -c 'cd ~/src/extractor-branch-x && headclaude --permission-mode plan \"\$(cat /tmp/task-h.prompt.md)\" && exec bash -l'"`
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}

	// Local (no server) has no local-shell-then-ssh double layer, so the
	// prompt substitution is embedded verbatim inside the single-quoted
	// bash -c argument.
	localCfg := &config.Config{Server: ""}
	gotLocal := buildRemoteCmd(localCfg, ModeFullTask, "h", "mycon_h", "", wd, launchCmd)
	wantLocal := `bash -c 'cd ~/src/extractor-branch-x && headclaude --permission-mode plan "$(cat /tmp/task-h.prompt.md)" && exec bash -l'`
	if gotLocal != wantLocal {
		t.Errorf("got %q\nwant %q", gotLocal, wantLocal)
	}
}

func TestBuildFollowupCmd(t *testing.T) {
	wd := "~/src/extractor-branch-x"
	defaultCmd := "headclaude --model opus"
	sessionName := "mycon_h"
	if got := buildFollowupCmd(ModeFullTask, "h", wd, "", false, true, true, defaultCmd, sessionName); !strings.Contains(got, "cd ~/src/extractor-branch-x && headclaude --model opus --name mycon_h --permission-mode plan \"$(cat /tmp/task-h.prompt.md)\"") {
		t.Errorf("ModeFullTask fresh: got %q", got)
	}
	if got := buildFollowupCmd(ModeWorktree, "h", wd, "", false, false, true, defaultCmd, sessionName); got != "cd ~/src/extractor-branch-x && headclaude --model opus --name mycon_h" {
		t.Errorf("ModeWorktree no prompt: got %q", got)
	}
	if got := buildFollowupCmd(ModeWorktree, "h", wd, "", false, true, true, defaultCmd, sessionName); !strings.Contains(got, "cd ~/src/extractor-branch-x && headclaude --model opus --name mycon_h --permission-mode plan \"$(cat /tmp/task-h.prompt.md)\"") {
		t.Errorf("ModeWorktree with prompt: got %q", got)
	}
	// Pool sessions pass forcePlan=false: the skill prompt runs without plan mode.
	if got := buildFollowupCmd(ModeWorktree, "h", wd, "", false, true, false, defaultCmd, sessionName); got != `cd ~/src/extractor-branch-x && headclaude --model opus --name mycon_h "$(cat /tmp/task-h.prompt.md)"` {
		t.Errorf("pool no-plan with prompt: got %q", got)
	}
	if got := buildFollowupCmd(ModeFullTask, "h", wd, "123.x", false, true, true, defaultCmd, sessionName); got != "" {
		t.Errorf("reattach should suppress followup: got %q", got)
	}
	if got := buildFollowupCmd(ModeHandleSession, "h", wd, "", false, false, true, defaultCmd, sessionName); got != "" {
		t.Errorf("ModeHandleSession should have no followup: got %q", got)
	}
	if got := buildFollowupCmd(ModeFullTask, "h", wd, "", true, true, true, defaultCmd, sessionName); got != "" {
		t.Errorf("noClaude ModeFullTask should suppress followup: got %q", got)
	}
	if got := buildFollowupCmd(ModeWorktree, "h", wd, "", true, false, true, defaultCmd, sessionName); got != "" {
		t.Errorf("noClaude ModeWorktree should suppress followup: got %q", got)
	}
	templateCmd := "kopencode --agent plan --prompt {prompt}"
	if got := buildFollowupCmd(ModeFullTask, "h", wd, "", false, true, true, templateCmd, sessionName); got != `cd ~/src/extractor-branch-x && kopencode --agent plan --prompt "$(cat /tmp/task-h.prompt.md)" --name mycon_h` {
		t.Errorf("template with prompt: got %q", got)
	}
	if got := buildFollowupCmd(ModeFullTask, "h", wd, "", false, false, true, templateCmd, sessionName); got != "cd ~/src/extractor-branch-x && kopencode --agent plan --prompt {prompt} --name mycon_h" {
		t.Errorf("template no prompt: got %q", got)
	}
}

func TestPoolLaunchPrompt(t *testing.T) {
	if got := poolLaunchPrompt(poolRoleWorker, "Implement issue #42.", "main"); got != "Implement issue #42.\n\nUse the pool-worker skill to implement this task, with base branch main." {
		t.Errorf("worker with task body: got %q", got)
	}
	if got := poolLaunchPrompt(poolRoleWorker, "", "main"); got != "Use the pool-worker skill to implement this task, with base branch main." {
		t.Errorf("worker with no task body: got %q", got)
	}
	if got := poolLaunchPrompt(poolRoleCoordinator, "Review against issue #42.", "main"); got != "Review against issue #42.\n\nUse the pool-coordinate skill, with PR base branch main." {
		t.Errorf("coordinator: got %q", got)
	}
}

func TestWorktreePath(t *testing.T) {
	// Mirrors scripts/worktree-checkout.sh: $(dirname REMOTE_REPO)/<prefix>-<sanitized-branch>
	// prefix defaults to repo basename when empty.
	cases := []struct {
		repo, branch, prefix, want string
	}{
		{"~/src/ncoderz/extractor", "9802-foo", "extractor", "~/src/ncoderz/extractor-9802-foo"},
		{"~/src/ncoderz/extractor/", "9802-foo", "extractor", "~/src/ncoderz/extractor-9802-foo"},
		{"~/src/ncoderz/extractor", "feature/abc", "extractor", "~/src/ncoderz/extractor-feature-abc"},
		{"~/src/ncoderz/bitmark-parser-generator", "feature/abc", "parser", "~/src/ncoderz/parser-feature-abc"},
		{"~/src/ncoderz/bitmark-parser-generator", "feature/abc", "", "~/src/ncoderz/bitmark-parser-generator-feature-abc"},
		{"/home/chris/src/repo", "x/y/z", "myprefix", "/home/chris/src/myprefix-x-y-z"},
	}
	for _, c := range cases {
		if got := worktreePath(c.repo, c.branch, c.prefix); got != c.want {
			t.Errorf("worktreePath(%q, %q, %q) = %q, want %q", c.repo, c.branch, c.prefix, got, c.want)
		}
	}
}

func TestParseScreenLs(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []screenSession
	}{
		{
			name:  "detached without timestamp",
			input: "\t12345.mycon_handle\t(Detached)\n",
			want:  []screenSession{{name: "mycon_handle", state: "Detached"}},
		},
		{
			name:  "detached with timestamp",
			input: "\t12345.mycon_handle\t(04/26/26 12:28:46)\t(Detached)\n",
			want:  []screenSession{{name: "mycon_handle", state: "Detached"}},
		},
		{
			name:  "attached with timestamp",
			input: "\t99999.extra_extract-may\t(04/26/26 12:28:46)\t(Attached)\n",
			want:  []screenSession{{name: "extra_extract-may", state: "Attached"}},
		},
		{
			name:  "no sessions",
			input: "No Sockets found in /tmp/screens/S-user.\n",
			want:  nil,
		},
		{
			name:  "multiple sessions",
			input: "\t111.cfg_a\t(01/01/26 10:00:00)\t(Detached)\n\t222.cfg_b\t(Attached)\n",
			want: []screenSession{
				{name: "cfg_a", state: "Detached"},
				{name: "cfg_b", state: "Attached"},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseScreenLs(c.input)
			if len(got) != len(c.want) {
				t.Fatalf("got %v sessions, want %v: %+v", len(got), len(c.want), got)
			}
			for i, s := range got {
				if s.name != c.want[i].name || s.state != c.want[i].state {
					t.Errorf("[%d] got {%q %q}, want {%q %q}", i, s.name, s.state, c.want[i].name, c.want[i].state)
				}
			}
		})
	}
}

func TestNewSafeName(t *testing.T) {
	for _, s := range []string{"Foo-bar_1.2", "9802-foo", "feat/x", ""} {
		if _, err := NewSafeName("handle", s); err != nil {
			t.Errorf("NewSafeName(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range []string{"has space", "a$b", "a`b", `a"b`, "a;b", "$(rm -rf /)", "a|b", "a&b", "a'b"} {
		_, err := NewSafeName("branch", s)
		if err == nil {
			t.Errorf("NewSafeName(%q) = nil, want error", s)
			continue
		}
		if !strings.Contains(err.Error(), "invalid branch") {
			t.Errorf("error for %q missing kind: %v", s, err)
		}
	}
}

func TestPlanSession(t *testing.T) {
	cfg := &config.Config{RemoteRepo: "~/src/extractor", WorktreePrefix: "extractor"}
	cases := []struct {
		name      string
		handle    string
		branch    string
		issueNum  string
		opts      openOptions
		session   string
		colorKey  string
		slug      string
		worktree  string
		worktreeB string
	}{
		{
			name: "bare handle", handle: "h", branch: "b",
			session: "mycon_h", colorKey: "", slug: "h",
			worktree: "~/src/extractor-b", worktreeB: "extractor-b",
		},
		{
			name: "pkg prefix override", handle: "h", branch: "b", opts: openOptions{pkg: "mypkg"},
			session: "mypkg_h", colorKey: "", slug: "h",
			worktree: "~/src/extractor-b", worktreeB: "extractor-b",
		},
		{
			name: "issue suffix", handle: "h", branch: "b", issueNum: "42",
			session: "mycon_h_42", colorKey: "", slug: "h",
			worktree: "~/src/extractor-b", worktreeB: "extractor-b",
		},
		{
			// Sibling-layout benchmark branches end in "-<label>", so the
			// colorKey is the worktree base with that suffix stripped.
			name: "benchmark label", handle: "h", branch: "b-fast", opts: openOptions{benchmarkLabel: "fast"},
			session: "mycon_h_fast", colorKey: "extractor-b", slug: "h-fast",
			worktree: "~/src/extractor-b-fast", worktreeB: "extractor-b-fast",
		},
		{
			// A PR-ref task's branch is the PR's own head branch name, which
			// usually has nothing to do with the PR number — prNum keeps the
			// PR number visible in the workdir/session name, same as an
			// issue-derived branch already carries its issue number.
			name: "pr suffix", handle: "h", branch: "feature-x", opts: openOptions{prNum: "99"},
			session: "mycon_h_pr99", colorKey: "", slug: "h",
			worktree: "~/src/extractor-pr-99-feature-x", worktreeB: "extractor-pr-99-feature-x",
		},
		{
			name: "pool worker", handle: "h", branch: "b",
			opts:    openOptions{benchmarkLabel: "fast", poolRole: poolRoleWorker, runDir: "/tmp/run"},
			session: "mycon_h_fast", colorKey: "run", slug: "h-fast",
			worktree: "/tmp/run/fast", worktreeB: "fast",
		},
		{
			name: "pool coordinator", handle: "h", branch: "b",
			opts:    openOptions{benchmarkLabel: "fast", poolRole: poolRoleCoordinator, runDir: "/tmp/run"},
			session: "mycon_h_fast_coordinator", colorKey: "run", slug: "h-fast-coordinator",
			worktree: "/tmp/run", worktreeB: "run",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := planSession(cfg, "mycon", c.handle, c.branch, c.issueNum, c.opts)
			want := openSessionPlan{
				sessionName:  c.session,
				colorKey:     c.colorKey,
				slug:         c.slug,
				worktreeDir:  c.worktree,
				worktreeBase: c.worktreeB,
			}
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestBuildTaskConf(t *testing.T) {
	cfg := &config.Config{RemoteRepo: "~/src/r", WorktreePrefix: "p", PostSetupCmd: "echo hi", IssueRepo: "org/repo"}

	tc := buildTaskConf(cfg, ModeWorktree, openOptions{}, "b", "", "~/src/r-b")
	if tc.Branch != "b" || tc.Issue != "" || tc.RunDir != "" || tc.WorktreeDir != "~/src/r-b" {
		t.Errorf("worktree only: got %+v", tc)
	}

	tc = buildTaskConf(cfg, ModeFullTask, openOptions{}, "b", "42", "~/src/r-b")
	if tc.Issue != "42" || tc.IssueRepo != "org/repo" || tc.WorktreeDir != "~/src/r-b" {
		t.Errorf("full task: got %+v", tc)
	}

	// A PR-ref task's worktree dir carries a "pr-<N>-" prefix the checkout
	// script's own branch-derived fallback doesn't know about (see
	// worktreeNameKey) — buildTaskConf must pass it through explicitly rather
	// than leaving WORKTREE_DIR unset in the conf.
	tc = buildTaskConf(cfg, ModeWorktree, openOptions{prNum: "99"}, "b", "", "~/src/r-pr-99-b")
	if tc.WorktreeDir != "~/src/r-pr-99-b" {
		t.Errorf("pr task: got %+v", tc)
	}

	tc = buildTaskConf(cfg, ModeWorktree, openOptions{poolRole: poolRoleWorker, runDir: "/tmp/run"}, "b", "", "/tmp/run/fast")
	if tc.RunDir != "/tmp/run" || tc.WorktreeDir != "/tmp/run/fast" || tc.Branch != "b" {
		t.Errorf("pool worker: got %+v", tc)
	}

	tc = buildTaskConf(cfg, ModeWorktree, openOptions{poolRole: poolRoleCoordinator, runDir: "/tmp/run"}, "b", "", "/tmp/run")
	if tc.RunDir != "/tmp/run" || tc.WorktreeDir != "" || tc.Branch != "" {
		t.Errorf("pool coordinator: got %+v", tc)
	}
}

func TestBuildTaskBody(t *testing.T) {
	cfg := &config.Config{IssueRepo: "org/repo", PlanningContext: "ctx-here"}

	body, err := buildTaskBody(cfg, ModeFullTask, openOptions{extraContext: "extra-here"}, "42")
	if err != nil {
		t.Fatalf("full task: %v", err)
	}
	for _, want := range []string{"https://github.com/org/repo/issues/42", "extra-here"} {
		if !strings.Contains(body, want) {
			t.Errorf("full task body missing %q:\n%s", want, body)
		}
	}

	body, err = buildTaskBody(cfg, ModeWorktree, openOptions{extraContext: "extra-here"}, "")
	if err != nil {
		t.Fatalf("worktree with context: %v", err)
	}
	if !strings.Contains(body, "extra-here") {
		t.Errorf("worktree body missing extra context:\n%s", body)
	}

	if body, err = buildTaskBody(cfg, ModeWorktree, openOptions{}, ""); err != nil || body != "" {
		t.Errorf("worktree without context: got (%q, %v), want empty", body, err)
	}
}

func TestSessionPromptFile_BenchmarkDoneMarker(t *testing.T) {
	slug := "open-test-promptfile"
	t.Cleanup(func() { os.Remove("/tmp/task-" + slug + ".prompt.md") })

	cfg := &config.Config{} // server "" => local write, so the prompt file is inspectable
	wrote, err := sessionPromptFile(cfg, openOptions{benchmarkLabel: "fast"}, slug, "body-here")
	if err != nil {
		t.Fatalf("sessionPromptFile: %v", err)
	}
	if !wrote {
		t.Fatal("wrote = false, want true")
	}
	content, err := os.ReadFile("/tmp/task-" + slug + ".prompt.md")
	if err != nil {
		t.Fatalf("read prompt file: %v", err)
	}
	for _, want := range []string{"body-here", ".clorchestrate-done"} {
		if !strings.Contains(string(content), want) {
			t.Errorf("prompt file missing %q:\n%s", want, content)
		}
	}
}

func TestMatchSessionLine(t *testing.T) {
	out := "\t1150910.deepseek\t(12/26/26 00:17:54)\t(Detached)\n" +
		"\t1150920.name-splitter_deep\t(12/26/26 00:17:55)\t(Detached)\n"

	t.Run("does not match a substring of another session's name", func(t *testing.T) {
		id, state := matchSessionLine(out, "deep")
		if id != "" || state != "" {
			t.Errorf("got id=%q state=%q, want no match (should not reuse unrelated session %q)", id, state, "deepseek")
		}
	})

	t.Run("matches the exact session name", func(t *testing.T) {
		id, state := matchSessionLine(out, "name-splitter_deep")
		if id != "1150920.name-splitter_deep" || state != "Detached" {
			t.Errorf("got id=%q state=%q, want id=%q state=%q", id, state, "1150920.name-splitter_deep", "Detached")
		}
	})
}

func TestBuildPrompt(t *testing.T) {
	got, err := prompts.Prompt(prompts.PromptData{
		IssueNum:        "42",
		IssueRepo:       "org/repo",
		IssueURL:        "https://github.com/org/repo/issues/42",
		PlanningContext: "ctx-here",
		ExtraContext:    "extra-here",
	})
	if err != nil {
		t.Fatalf("prompts.Issue: %v", err)
	}
	for _, want := range []string{
		"issue #42 in org/repo",
		"https://github.com/org/repo/issues/42",
		"ctx-here",
		"extra-here",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q:\n%s", want, got)
		}
	}
}
