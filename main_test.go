package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestReposCannotStartPrograms(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "program-ran")
	program := filepath.Join(root, "program.sh")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	missingObject := strings.Repeat("12", 20)

	for name, config := range map[string][]string{
		"signature check": {"log.showSignature=true", "gpg.program=" + program},
		"ssh fetch":       {"mailmap.blob=" + missingObject, "remote.origin.url=ssh://host/repo", "core.sshCommand=" + program},
		"ext fetch":       {"mailmap.blob=" + missingObject, "remote.origin.url=ext::" + program, "protocol.ext.allow=always"},
	} {
		repo := filepath.Join(root, strings.ReplaceAll(name, " ", "-"))
		git(t, root, "init", "-b", "main", repo)
		git(t, repo, "config", "user.name", "Dev")
		git(t, repo, "config", "user.email", "dev@example.com")
		git(t, repo, "commit", "--allow-empty", "-m", "first")
		signCommit(t, repo)
		for _, setting := range append(config, "core.repositoryFormatVersion=1", "extensions.partialClone=origin", "remote.origin.promisor=true") {
			key, value, _ := strings.Cut(setting, "=")
			git(t, repo, "config", key, value)
		}

		countCommits(repo, dayOf(time.Now()))
		countPushes(repo, dayOf(time.Now()))
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s: the repo's config started a program", name)
			os.Remove(marker)
		}
	}
}

func signCommit(t *testing.T, repo string) {
	t.Helper()
	commit, err := run(repo, "git", "cat-file", "commit", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	header, message, _ := strings.Cut(commit, "\n\n")
	signed := header + "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\n" + message
	file := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(file, []byte(signed), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := run(repo, "git", "hash-object", "-t", "commit", "-w", file)
	if err != nil {
		t.Fatal(err)
	}
	git(t, repo, "update-ref", "refs/heads/main", strings.TrimSpace(id))
}

func TestRunDoesNotWaitForLeftoverChildren(t *testing.T) {
	started := time.Now()
	if out, err := run("", "sh", "-c", "echo done; sleep 20 &"); out != "done\n" || err != nil {
		t.Errorf("run = %q, %v, want the command's output", out, err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("run waited %v for a child that kept its output open", elapsed)
	}
}
