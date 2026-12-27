package github

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

type DevelopArgs struct {
	IssueNum         string
	IssueRepo        string
	BranchRepo       string
	Base             string
	BranchNameFormat string // tokens {issue} {handle} replaced before calling gh
	Handle           string
	BranchName       string // explicit branch name; overrides BranchNameFormat when set
}

// runFunc is the subprocess runner. Replaced in tests.
var runFunc = func(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	return cmd.CombinedOutput()
}

// DevelopBranch runs `gh issue develop` and returns the branch name.
func DevelopBranch(a DevelopArgs) (string, error) {
	args := []string{
		"issue", "develop", a.IssueNum,
		"--repo", a.IssueRepo,
		"--branch-repo", a.BranchRepo,
		"--base", a.Base,
	}
	if a.BranchName != "" {
		args = append(args, "--name", a.BranchName)
	} else if a.BranchNameFormat != "" {
		args = append(args, "--name", FormatBranchName(a.BranchNameFormat, a.IssueNum, a.Handle))
	}
	out, err := runFunc("gh", args...)
	if err != nil {
		return "", fmt.Errorf("gh issue develop: %w: %s", err, string(out))
	}
	branch, ok := ParseBranchFromOutput(string(out))
	if !ok {
		return "", fmt.Errorf("could not parse branch name from gh output: %s", string(out))
	}
	return branch, nil
}

// DefaultBranch returns the repo's default branch (e.g. "main", "master") as
// reported by GitHub.
func DefaultBranch(repo string) (string, error) {
	out, err := runFunc("gh", "repo", "view", repo, "--json", "defaultBranchRef", "--jq", ".defaultBranchRef.name")
	if err != nil {
		return "", fmt.Errorf("gh repo view %s: %w: %s", repo, err, string(out))
	}
	branch := strings.TrimSpace(string(out))
	if branch == "" {
		return "", fmt.Errorf("gh repo view %s: empty default branch", repo)
	}
	return branch, nil
}

// FormatBranchName substitutes {issue} and {handle} tokens.
func FormatBranchName(format, issue, handle string) string {
	s := strings.ReplaceAll(format, "{issue}", issue)
	s = strings.ReplaceAll(s, "{handle}", handle)
	return s
}

// ListLinkedBranches returns branch names already linked to the given issue
// that live in branchRepo. An issue can have development branches in several
// repos (one per package working on it), and those branches often share a
// name, so branches from other repos must not be matched — they don't exist
// in the repo this run will check out from. branchRepo may be "" to return
// every linked branch regardless of repo.
func ListLinkedBranches(issueNum, issueRepo, branchRepo string) ([]string, error) {
	out, err := runFunc("gh", "issue", "develop", issueNum, "--repo", issueRepo, "--list")
	if err != nil {
		return nil, fmt.Errorf("gh issue develop --list: %w: %s", err, string(out))
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		b, repo, ok := ParseLinkedBranchLine(line)
		if !ok {
			continue
		}
		if branchRepo != "" && !strings.EqualFold(repo, branchRepo) {
			continue
		}
		branches = append(branches, b)
	}
	return branches, nil
}

// ParseLinkedBranchLine parses one line of `gh issue develop --list` output,
// which is "<branch>\t<url>" where the url is
// https://github.com/<owner>/<repo>/tree/<branch>.
func ParseLinkedBranchLine(line string) (branch, repo string, ok bool) {
	fields := strings.Split(strings.TrimSpace(line), "\t")
	if len(fields) < 2 {
		return "", "", false
	}
	branch = strings.TrimSpace(fields[0])
	url := strings.TrimSpace(fields[1])
	if branch == "" {
		return "", "", false
	}
	// Repo is the two path segments between the host and /tree/.
	treeIdx := strings.Index(url, "/tree/")
	if treeIdx < 0 {
		return "", "", false
	}
	path := strings.Trim(url[:treeIdx], "/")
	segments := strings.Split(path, "/")
	if len(segments) < 2 {
		return "", "", false
	}
	repo = segments[len(segments)-2] + "/" + segments[len(segments)-1]
	return branch, repo, true
}

// IsIssueClosed returns true when the issue's state is not OPEN.
func IsIssueClosed(issueNum, issueRepo string) (bool, error) {
	out, err := runFunc("gh", "issue", "view", issueNum, "--repo", issueRepo, "--json", "state", "--jq", ".state")
	if err != nil {
		return false, fmt.Errorf("gh issue view: %w: %s", err, string(out))
	}
	state := strings.TrimSpace(string(out))
	return state != "OPEN", nil
}

// PRHead describes a pull request's head branch, as reported by `gh pr view`.
type PRHead struct {
	Branch            string // headRefName
	Repo              string // owner/repo the head branch actually lives in
	IsCrossRepository bool   // true when the PR is from a fork
}

// ResolvePRHead returns the head branch of pull request prNum in repo.
func ResolvePRHead(prNum, repo string) (PRHead, error) {
	out, err := runFunc("gh", "pr", "view", prNum,
		"--repo", repo,
		"--json", "headRefName,headRepositoryOwner,headRepository,isCrossRepository",
	)
	if err != nil {
		return PRHead{}, fmt.Errorf("gh pr view: %w: %s", err, string(out))
	}
	var parsed struct {
		HeadRefName        string `json:"headRefName"`
		HeadRepositoryOwner struct {
			Login string `json:"login"`
		} `json:"headRepositoryOwner"`
		HeadRepository struct {
			Name string `json:"name"`
		} `json:"headRepository"`
		IsCrossRepository bool `json:"isCrossRepository"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return PRHead{}, fmt.Errorf("parse gh pr view output: %w: %s", err, string(out))
	}
	return PRHead{
		Branch:            parsed.HeadRefName,
		Repo:              parsed.HeadRepositoryOwner.Login + "/" + parsed.HeadRepository.Name,
		IsCrossRepository: parsed.IsCrossRepository,
	}, nil
}

// Issue is one issue returned by ListAssignedIssues.
type Issue struct {
	Number                         int    `json:"number"`
	Title                          string `json:"title"`
	Body                           string `json:"body"`
	URL                            string `json:"url"`
	State                          string `json:"state"`
	CreatedAt                      string `json:"createdAt"`
	ClosedByPullRequestsReferences []struct {
		Number int `json:"number"`
	} `json:"closedByPullRequestsReferences"`
}

// ListAssignedIssues returns open issues in issueRepo assigned to the
// authenticated gh user.
func ListAssignedIssues(issueRepo string) ([]Issue, error) {
	out, err := runFunc("gh", "issue", "list",
		"--repo", issueRepo,
		"--assignee", "@me",
		"--state", "open",
		"--json", "number,title,body,url,state,createdAt,closedByPullRequestsReferences",
		"--limit", "500",
	)
	if err != nil {
		return nil, fmt.Errorf("gh issue list: %w: %s", err, string(out))
	}
	var issues []Issue
	if err := json.Unmarshal(out, &issues); err != nil {
		return nil, fmt.Errorf("parse gh issue list output: %w: %s", err, string(out))
	}
	return issues, nil
}

// ParseBranchFromOutput extracts the branch name from `gh issue develop` output,
// which typically prints a URL ending in the branch: .../tree/<branch-name>
func ParseBranchFromOutput(out string) (string, bool) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		idx := strings.LastIndexByte(line, '/')
		if idx < 0 || idx == len(line)-1 {
			continue
		}
		return line[idx+1:], true
	}
	return "", false
}
