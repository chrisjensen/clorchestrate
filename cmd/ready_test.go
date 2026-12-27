package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chrisjensen/clorchestrate/internal/config"
)

func TestMatchPackage(t *testing.T) {
	packages := []config.Package{{Name: "extractor"}, {Name: "bookapi"}}

	cases := []struct {
		title string
		want  string
	}{
		{"AI Extractor: New issue", "extractor"},
		{"Bitbook API: New issue", "bookapi"},
		{"Unrelated thing: do stuff", ""},
	}
	for _, c := range cases {
		if got := matchPackage(c.title, packages); got != c.want {
			t.Errorf("matchPackage(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

func TestKebabTitle(t *testing.T) {
	cases := []struct {
		title string
		want  string
	}{
		{"AI Extractor: New issue", "new-issue"},
		{"Fix the Thing!!", "fix-the-thing"},
		{"Bitbook API: Handle 500s gracefully", "handle-500s-gracefully"},
	}
	for _, c := range cases {
		if got := kebabTitle(c.title); got != c.want {
			t.Errorf("kebabTitle(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

func TestHasWorktreeForIssue(t *testing.T) {
	parent := t.TempDir()
	if err := os.Mkdir(filepath.Join(parent, "myrepo-42-fix-thing"), 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{RemoteRepo: filepath.Join(parent, "myrepo")}

	got, err := hasWorktreeForIssue(cfg, "42")
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Error("want true for issue 42, got false")
	}

	got, err = hasWorktreeForIssue(cfg, "99")
	if err != nil {
		t.Fatal(err)
	}
	if got {
		t.Error("want false for issue 99, got true")
	}
}
