package cmd

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/chrisjensen/clorchestrate/internal/clilog"
	"github.com/chrisjensen/clorchestrate/internal/config"
	"github.com/chrisjensen/clorchestrate/internal/github"
	"github.com/chrisjensen/clorchestrate/internal/taskfile"
	"github.com/spf13/cobra"
)

func NewReadyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ready <config> <tasks.md>",
		Short: "append new issues assigned to you to a batch task file",
		Long: `Looks up open issues assigned to you in the config's issue repo and prepends
one batch-formatted task section per issue not already represented in
<tasks.md> and not already in flight (closed, has a linked branch, has a
linked PR, or already has a worktree on disk).

New sections are inserted at the top of the file, most-recently-created
issue first, ahead of whatever is already there — existing entries are left
untouched otherwise. Review and edit the new sections (fill in
'package:'/'command:' where left blank), then run 'batch <config>
<tasks.md>'.`,
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeConfigPaths,
		RunE: func(cmd *cobra.Command, args []string) error {
			return readyRun(args[0], args[1])
		},
	}
	return cmd
}

func readyRun(configArg, tasksPath string) error {
	configPath, err := resolveConfigPath(configArg)
	if err != nil {
		return err
	}
	cfg, err := config.Parse(configPath)
	if err != nil {
		return err
	}
	if cfg.IssueRepo == "" {
		return fmt.Errorf("config %s has no issue_repo set", configPath)
	}

	issues, err := github.ListAssignedIssues(cfg.IssueRepo)
	if err != nil {
		return err
	}

	existing, err := existingIssueNumbers(tasksPath)
	if err != nil {
		return err
	}

	var skipped int
	var matched []github.Issue
	for _, issue := range issues {
		numStr := strconv.Itoa(issue.Number)
		if existing[numStr] {
			continue
		}
		if issue.State != "OPEN" {
			skipped++
			continue
		}
		if len(issue.ClosedByPullRequestsReferences) > 0 {
			skipped++
			continue
		}
		branches, err := github.ListLinkedBranches(numStr, cfg.IssueRepo, cfg.BranchRepo)
		if err != nil {
			return fmt.Errorf("issue #%s: check linked branches: %w", numStr, err)
		}
		if len(branches) > 0 {
			skipped++
			continue
		}
		hasDir, err := hasWorktreeForIssue(cfg, numStr)
		if err != nil {
			return fmt.Errorf("issue #%s: check worktree dirs: %w", numStr, err)
		}
		if hasDir {
			skipped++
			continue
		}

		matched = append(matched, issue)
	}

	if len(matched) == 0 {
		clilog.Printf(os.Stderr, "no new tasks (%d issue(s) already in flight or already listed)\n", skipped)
		return nil
	}

	// Most-recently-created issue first, so the newest work lands at the top
	// of the file. CreatedAt is RFC3339, so a plain string comparison sorts
	// chronologically.
	sort.SliceStable(matched, func(i, j int) bool {
		return matched[i].CreatedAt > matched[j].CreatedAt
	})

	sections := make([]string, len(matched))
	for i, issue := range matched {
		sections[i] = taskSection(cfg, issue)
	}

	var out strings.Builder
	out.WriteString(strings.Join(sections, "\n---\n\n"))

	existingContent, err := os.ReadFile(tasksPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", tasksPath, err)
	}
	if len(existingContent) > 0 {
		out.WriteString("\n---\n\n")
		out.Write(existingContent)
	}

	if err := os.WriteFile(tasksPath, []byte(out.String()), 0644); err != nil {
		return fmt.Errorf("write %s: %w", tasksPath, err)
	}

	clilog.Printf(os.Stderr, "added %d task(s) to the top of %s (%d skipped — already in flight or already listed)\n", len(sections), tasksPath, skipped)
	return nil
}

// existingIssueNumbers returns the set of issue numbers already referenced
// in tasksPath. A missing file is not an error — ready creates it.
func existingIssueNumbers(tasksPath string) (map[string]bool, error) {
	nums := map[string]bool{}
	if _, err := os.Stat(tasksPath); os.IsNotExist(err) {
		return nums, nil
	}
	tasks, err := taskfile.Parse(tasksPath)
	if err != nil {
		return nil, fmt.Errorf("parse existing %s: %w", tasksPath, err)
	}
	for _, t := range tasks {
		if t.IssueNum != "" {
			nums[t.IssueNum] = true
		}
	}
	return nums, nil
}

// taskSection returns one batch-formatted task section for issue, without a
// leading or trailing separator — callers join sections with "\n---\n".
func taskSection(cfg *config.Config, issue github.Issue) string {
	pkgName := matchPackage(issue.Title, cfg.Packages)
	commands := cfg.DefaultCommands
	if pkgName != "" {
		for _, pkg := range cfg.Packages {
			if pkg.Name == pkgName && len(pkg.DefaultCommands) > 0 {
				commands = pkg.DefaultCommands
				break
			}
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "## %s\n%s\n", kebabTitle(issue.Title), issue.URL)
	if pkgName != "" {
		fmt.Fprintf(&out, "package: %s\n", pkgName)
	}
	if len(commands) > 0 {
		fmt.Fprintf(&out, "command: %s\n", strings.Join(commands, ","))
	}
	out.WriteString("\n")
	out.WriteString(strings.TrimSpace(issue.Body))
	out.WriteString("\n")
	return out.String()
}

// titlePrefix returns the part of title before its first ':', or the whole
// title when there's no colon.
func titlePrefix(title string) string {
	if idx := strings.Index(title, ":"); idx >= 0 {
		return title[:idx]
	}
	return title
}

// titleSuffix returns the part of title after its first ':', or the whole
// title when there's no colon.
func titleSuffix(title string) string {
	if idx := strings.Index(title, ":"); idx >= 0 {
		return title[idx+1:]
	}
	return title
}

var nonAlnumRE = regexp.MustCompile(`[^a-z0-9]+`)

// normalizeForMatch lowercases s and strips everything but letters/digits.
func normalizeForMatch(s string) string {
	return nonAlnumRE.ReplaceAllString(strings.ToLower(s), "")
}

// matchPackage fuzzy-matches an issue title against the config's packages:
// the part of the title before a ':' (or the whole title) is normalized
// (lowercased, non-alphanumerics stripped) and checked for containing each
// package's normalized name. The longest matching package name wins; no
// match returns "".
func matchPackage(title string, packages []config.Package) string {
	norm := normalizeForMatch(titlePrefix(title))
	best := ""
	for _, pkg := range packages {
		pn := normalizeForMatch(pkg.Name)
		if pn == "" || !strings.Contains(norm, pn) {
			continue
		}
		if len(pn) > len(normalizeForMatch(best)) {
			best = pkg.Name
		}
	}
	return best
}

var kebabSepRE = regexp.MustCompile(`[^a-z0-9]+`)

// kebabTitle converts the part of title after a ':' (or the whole title) to
// kebab-case.
func kebabTitle(title string) string {
	s := strings.ToLower(strings.TrimSpace(titleSuffix(title)))
	s = kebabSepRE.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// hasWorktreeForIssue reports whether any existing worktree directory for
// cfg's repo(s) (top-level, or every package's repo) appears to belong to
// issueNum — its basename contains the issue number as a token, matching the
// default "<issue>-<handle>" branch/worktree naming.
func hasWorktreeForIssue(cfg *config.Config, issueNum string) (bool, error) {
	type target struct {
		remoteRepo string
		prefix     string
	}
	var targets []target
	if len(cfg.Packages) == 0 {
		targets = append(targets, target{cfg.RemoteRepo, cfg.WorktreePrefix})
	}
	for _, pkg := range cfg.Packages {
		if pkg.RemoteRepo != "" {
			targets = append(targets, target{pkg.RemoteRepo, pkg.WorktreePrefix})
		}
	}

	for _, t := range targets {
		if t.remoteRepo == "" {
			continue
		}
		repo := strings.TrimRight(t.remoteRepo, "/")
		lastSlash := strings.LastIndex(repo, "/")
		if lastSlash < 0 {
			continue
		}
		parent := repo[:lastSlash]
		prefix := t.prefix
		if prefix == "" {
			prefix = repo[lastSlash+1:]
		}
		dirs, err := listWorktreeDirs(cfg.Server, parent, prefix)
		if err != nil {
			return false, err
		}
		for _, dir := range dirs {
			if worktreeDirMatchesIssue(dir, issueNum) {
				return true, nil
			}
		}
	}
	return false, nil
}

// worktreeDirMatchesIssue reports whether dir's basename contains issueNum
// as a token bounded by '-' or the start of the string, matching the
// "<issue>-<handle>" default naming deriveBranchBase produces.
func worktreeDirMatchesIssue(dir, issueNum string) bool {
	base := dir
	if idx := strings.LastIndex(dir, "/"); idx >= 0 {
		base = dir[idx+1:]
	}
	return base == issueNum ||
		strings.HasPrefix(base, issueNum+"-") ||
		strings.Contains(base, "-"+issueNum+"-") ||
		strings.HasSuffix(base, "-"+issueNum)
}
