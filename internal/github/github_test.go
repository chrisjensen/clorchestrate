package github

import (
	"testing"
)

func TestParseBranchFromOutput(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{
			"standard gh output",
			"https://github.com/org/repo/tree/123-my-feature\n",
			"123-my-feature",
			true,
		},
		{
			"trailing newlines",
			"https://github.com/org/repo/tree/feature/123\n\n\n",
			"123",
			true,
		},
		{
			"empty output",
			"",
			"",
			false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ParseBranchFromOutput(c.in)
			if ok != c.ok {
				t.Errorf("ok = %v, want %v", ok, c.ok)
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestListLinkedBranches_FiltersByBranchRepo(t *testing.T) {
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })
	runFunc = func(name string, args ...string) ([]byte, error) {
		return []byte("11338-text-area-zai\thttps://github.com/org/extractor/tree/11338-text-area-zai\n" +
			"feature/11338-compare\thttps://github.com/org/pdf-compare/tree/feature/11338-compare\n"), nil
	}

	got, err := ListLinkedBranches("11338", "org/issues", "org/pdf-compare")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "feature/11338-compare" {
		t.Errorf("got %v, want [feature/11338-compare]", got)
	}
}

func TestListLinkedBranches_NoMatchingRepo(t *testing.T) {
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })
	runFunc = func(name string, args ...string) ([]byte, error) {
		return []byte("11338-text-area-zai\thttps://github.com/org/extractor/tree/11338-text-area-zai\n"), nil
	}

	got, err := ListLinkedBranches("11338", "org/issues", "org/pdf-compare")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

func TestFormatBranchName(t *testing.T) {
	got := FormatBranchName("feature/{issue}-{handle}", "42", "my-task")
	if got != "feature/42-my-task" {
		t.Errorf("got %q", got)
	}
}

func TestIsIssueClosed(t *testing.T) {
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })

	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{"open issue", "OPEN\n", false},
		{"closed issue", "CLOSED\n", true},
		{"merged PR", "MERGED\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runFunc = func(name string, args ...string) ([]byte, error) {
				return []byte(c.output), nil
			}
			got, err := IsIssueClosed("42", "org/repo")
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestListAssignedIssues(t *testing.T) {
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })
	var gotArgs []string
	runFunc = func(name string, args ...string) ([]byte, error) {
		gotArgs = args
		return []byte(`[
			{"number": 42, "title": "AI Extractor: New issue", "body": "do the thing", "url": "https://github.com/org/issues/issues/42", "state": "OPEN", "closedByPullRequestsReferences": []},
			{"number": 43, "title": "Has a PR", "body": "", "url": "", "state": "OPEN", "closedByPullRequestsReferences": [{"number": 7}]}
		]`), nil
	}

	got, err := ListAssignedIssues("org/issues")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d issues, want 2", len(got))
	}
	if got[0].Number != 42 || got[0].Title != "AI Extractor: New issue" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if len(got[1].ClosedByPullRequestsReferences) != 1 || got[1].ClosedByPullRequestsReferences[0].Number != 7 {
		t.Errorf("got[1].ClosedByPullRequestsReferences = %+v", got[1].ClosedByPullRequestsReferences)
	}

	found := false
	for i, a := range gotArgs {
		if a == "--repo" && i+1 < len(gotArgs) && gotArgs[i+1] == "org/issues" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing --repo org/issues in args %v", gotArgs)
	}
}

func TestDevelopBranch_PassesArgs(t *testing.T) {
	var gotName string
	var gotArgs []string
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })
	runFunc = func(name string, args ...string) ([]byte, error) {
		gotName = name
		gotArgs = args
		return []byte("https://github.com/org/repo/tree/my-branch\n"), nil
	}

	branch, err := DevelopBranch(DevelopArgs{
		IssueNum:         "42",
		IssueRepo:        "org/issues",
		BranchRepo:       "org/branches",
		Base:             "main",
		BranchNameFormat: "feat/{issue}-{handle}",
		Handle:           "task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if branch != "my-branch" {
		t.Errorf("branch = %q", branch)
	}
	if gotName != "gh" {
		t.Errorf("cmd = %q", gotName)
	}
	wantFlags := map[string]string{
		"--repo":        "org/issues",
		"--branch-repo": "org/branches",
		"--base":        "main",
		"--name":        "feat/42-task",
	}
	for flag, want := range wantFlags {
		found := false
		for i, a := range gotArgs {
			if a == flag && i+1 < len(gotArgs) && gotArgs[i+1] == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing %s=%s in args %v", flag, want, gotArgs)
		}
	}
}

func TestResolvePRHead(t *testing.T) {
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })
	var gotArgs []string
	runFunc = func(name string, args ...string) ([]byte, error) {
		gotArgs = args
		return []byte(`{"headRefName":"my-feature","headRepositoryOwner":{"login":"org"},"headRepository":{"name":"repo"},"isCrossRepository":false}`), nil
	}

	got, err := ResolvePRHead("42", "org/repo")
	if err != nil {
		t.Fatal(err)
	}
	want := PRHead{Branch: "my-feature", Repo: "org/repo", IsCrossRepository: false}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	found := false
	for i, a := range gotArgs {
		if a == "--repo" && i+1 < len(gotArgs) && gotArgs[i+1] == "org/repo" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing --repo org/repo in args %v", gotArgs)
	}
}

func TestResolvePRHead_CrossRepository(t *testing.T) {
	origRun := runFunc
	t.Cleanup(func() { runFunc = origRun })
	runFunc = func(name string, args ...string) ([]byte, error) {
		return []byte(`{"headRefName":"my-feature","headRepositoryOwner":{"login":"someone"},"headRepository":{"name":"repo"},"isCrossRepository":true}`), nil
	}

	got, err := ResolvePRHead("42", "org/repo")
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsCrossRepository || got.Repo != "someone/repo" {
		t.Errorf("got %+v", got)
	}
}
