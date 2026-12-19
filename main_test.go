package main

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGitCounts(t *testing.T) {
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	repo := filepath.Join(root, "work", "app")

	git(t, root, "init", "--bare", "-b", "main", remote)
	git(t, root, "init", "-b", "main", repo)
	git(t, repo, "config", "user.name", "Dev One")
	git(t, repo, "config", "user.email", "dev+one@example.com")
	git(t, repo, "commit", "--allow-empty", "-m", "first")
	git(t, repo, "commit", "--allow-empty", "-m", "second")
	git(t, repo, "-c", "user.email=other@example.com", "commit", "--allow-empty", "-m", "someone else")
	git(t, repo, "remote", "add", "origin", remote)
	git(t, repo, "push", "-u", "origin", "main")

	midnight := time.Now().Truncate(24 * time.Hour).Add(-24 * time.Hour)

	if repos := findRepos([]string{root}); len(repos) != 1 || repos[0] != repo {
		t.Fatalf("findRepos = %v, want [%s]", repos, repo)
	}
	if got := countCommits(repo, period{midnight, time.Now().Add(time.Minute)}); got != 2 {
		t.Errorf("countCommits = %d, want 2", got)
	}
	if got := countPushes(repo, period{midnight, time.Now().Add(time.Minute)}); got != 1 {
		t.Errorf("countPushes = %d, want 1", got)
	}
	if got := countPushes(repo, period{time.Now().Add(time.Hour), time.Now().Add(2 * time.Hour)}); got != 0 {
		t.Errorf("countPushes after the push = %d, want 0", got)
	}
	if got := countCommits(repo, period{midnight, time.Now().Add(-time.Hour)}); got != 0 {
		t.Errorf("countCommits before the commits = %d, want 0", got)
	}
}
