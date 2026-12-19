package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fill(template string, now, earlier time.Time) string {
	return strings.NewReplacer("NOW", now.UTC().Format(time.RFC3339Nano), "EARLIER", earlier.UTC().Format(time.RFC3339Nano)).Replace(template)
}

func TestClaudeCode(t *testing.T) {
	root := t.TempDir()
	now, since, earlier := time.Now(), time.Now().Add(-time.Hour), time.Now().Add(-2*time.Hour)
	lines := []string{
		`{"type":"user","timestamp":"NOW","sessionId":"s1","origin":{"kind":"human"},"message":{"role":"user","content":"fix the bug"}}`,
		`{"type":"user","timestamp":"NOW","sessionId":"s1","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"user","timestamp":"NOW","sessionId":"s1","origin":{"kind":"task-notification"},"message":{"role":"user","content":"done"}}`,
		`{"type":"user","timestamp":"NOW","sessionId":"s1","message":{"role":"user","content":"legacy typed prompt"}}`,
		`{"type":"user","timestamp":"NOW","sessionId":"s1","isCompactSummary":true,"message":{"role":"user","content":"This session is being continued from a previous conversation"}}`,
		`{"type":"user","timestamp":"NOW","sessionId":"s2","message":{"role":"user","content":"<command-name>/clear</command-name>"}}`,
		`{"type":"assistant","timestamp":"NOW","sessionId":"s1","message":{"id":"m1","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000}}}`,
		`{"type":"assistant","timestamp":"NOW","sessionId":"s1","message":{"id":"m1","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000}}}`,
		`{"type":"assistant","timestamp":"EARLIER","sessionId":"s1","message":{"id":"m0","usage":{"input_tokens":999,"output_tokens":999}}}`,
		`not json`,
	}
	for i := range lines {
		lines[i] = fill(lines[i], now, earlier)
	}
	writeFile(t, filepath.Join(root, "projects", "p1", "s1.jsonl"), lines...)
	writeFile(t, filepath.Join(root, "projects", "p1", "s1", "subagents", "agent-a.jsonl"),
		fill(`{"type":"user","timestamp":"NOW","sessionId":"s1","isSidechain":true,"message":{"role":"user","content":"subtask"}}`, now, earlier),
		fill(`{"type":"assistant","timestamp":"NOW","sessionId":"s1","isSidechain":true,"message":{"id":"m3","usage":{"input_tokens":2,"output_tokens":3}}}`, now, earlier),
	)

	stats := collectClaudeCode([]string{root}, period{since, now.Add(time.Minute)})
	if stats == nil {
		t.Fatal("Claude Code not detected")
	}
	if stats.Sessions != 1 || stats.Prompts != 2 {
		t.Errorf("sessions=%d prompts=%d, want 1 and 2", stats.Sessions, stats.Prompts)
	}
	if got := stats.Tokens; got.Input != 12 || got.Output != 8 || got.Cache.Write != 100 || got.Cache.Read != 1000 {
		t.Errorf("tokens = %+v", got)
	}
	if collectClaudeCode([]string{t.TempDir()}, period{since, now.Add(time.Minute)}) != nil {
		t.Error("detected Claude Code without a projects dir")
	}
}

func TestCodex(t *testing.T) {
	home := t.TempDir()
	now, since, earlier := time.Now(), time.Now().Add(-time.Hour), time.Now().Add(-2*time.Hour)
	lines := []string{
		`{"timestamp":"EARLIER","type":"session_meta","payload":{"id":"t1"}}`,
		`{"timestamp":"EARLIER","type":"event_msg","payload":{"type":"user_message","message":"yesterday"}}`,
		`{"timestamp":"EARLIER","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":10,"reasoning_output_tokens":2}}}}`,
		`{"timestamp":"NOW","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>"}]}}`,
		`{"timestamp":"NOW","type":"event_msg","payload":{"type":"user_message","message":"today"}}`,
		`{"timestamp":"NOW","type":"event_msg","payload":{"type":"token_count","info":null}}`,
		`{"timestamp":"NOW","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":300,"cached_input_tokens":140,"output_tokens":50,"reasoning_output_tokens":12}}}}`,
	}
	for i := range lines {
		lines[i] = fill(lines[i], now, earlier)
	}
	writeFile(t, filepath.Join(home, "sessions", "2026", "12", "06", "rollout-a.jsonl"), lines...)
	writeFile(t, filepath.Join(home, "sessions", "2026", "12", "05", "rollout-idle.jsonl"),
		fill(`{"timestamp":"EARLIER","type":"event_msg","payload":{"type":"user_message","message":"old"}}`, now, earlier))

	stats := collectCodex([]string{home}, period{since, now.Add(time.Minute)})
	if stats == nil {
		t.Fatal("Codex not detected")
	}
	if stats.Sessions != 1 || stats.Prompts != 1 {
		t.Errorf("sessions=%d prompts=%d, want 1 and 1", stats.Sessions, stats.Prompts)
	}
	if got := stats.Tokens; got.Input != 100 || got.Cache.Read != 100 || got.Output != 40 || got.Reasoning != 10 {
		t.Errorf("tokens = %+v", got)
	}
}

func TestGemini(t *testing.T) {
	tmp := t.TempDir()
	now, since, earlier := time.Now(), time.Now().Add(-time.Hour), time.Now().Add(-2*time.Hour)
	lines := []string{
		`{"sessionId":"abc","projectHash":"h","startTime":"EARLIER","lastUpdated":"NOW","kind":"main"}`,
		`{"id":"u1","timestamp":"NOW","type":"user","content":[{"text":"hello"}]}`,
		`{"id":"g0","timestamp":"EARLIER","type":"gemini","tokens":{"input":999,"output":999,"cached":0,"total":1998}}`,
		`{"id":"g1","timestamp":"NOW","type":"gemini","tokens":{"input":100,"output":20,"cached":30,"thoughts":5,"total":125}}`,
		`{"id":"i1","timestamp":"NOW","type":"info","content":"note"}`,
		`{"$set":{"lastUpdated":"NOW"}}`,
	}
	for i := range lines {
		lines[i] = fill(lines[i], now, earlier)
	}
	writeFile(t, filepath.Join(tmp, "app", "chats", "session-2026-12-06T10-00-abc.jsonl"), lines...)
	writeFile(t, filepath.Join(tmp, "app", "chats", "abc", "sub1.jsonl"),
		fill(`{"id":"su","timestamp":"NOW","type":"user","content":"delegated"}`, now, earlier),
		fill(`{"id":"sg","timestamp":"NOW","type":"gemini","tokens":{"input":10,"output":1,"cached":0,"total":11}}`, now, earlier))
	writeFile(t, filepath.Join(tmp, "old", "chats", "session-legacy.json"),
		fill(`{"sessionId":"old","messages":[{"id":"lu","timestamp":"NOW","type":"user","content":"hi"}]}`, now, earlier))
	writeFile(t, filepath.Join(tmp, "app", "logs.json"),
		fill(`{"messages":[{"id":"x","timestamp":"NOW","type":"user"}]}`, now, earlier))

	stats := collectGemini(tmp, period{since, now.Add(time.Minute)})
	if stats == nil {
		t.Fatal("Gemini CLI not detected")
	}
	if stats.Sessions != 2 || stats.Prompts != 2 {
		t.Errorf("sessions=%d prompts=%d, want 2 and 2", stats.Sessions, stats.Prompts)
	}
	if got := stats.Tokens; got.Input != 80 || got.Cache.Read != 30 || got.Output != 21 || got.Reasoning != 5 {
		t.Errorf("tokens = %+v", got)
	}
}

func TestOpenCodeRunsWithoutASharedServer(t *testing.T) {
	for name, script := range map[string]string{
		"current version": `case "$*" in *--help) echo '  --standalone  private server';; *--standalone) echo '{"prompts":7}';; *) touch "$0.shared";; esac`,
		"failing version": `case "$*" in *--help) echo '  --standalone  private server';; api*--standalone) echo '{"data":{"prompts":7}}';; *--standalone) exit 1;; *--version) ;; *) touch "$0.shared";; esac`,
		"older version":   `case "$*" in *--help) echo '  --json';; *--standalone) exit 1;; *) echo '{"prompts":7}'; sleep 4 & esac`,
	} {
		dir := t.TempDir()
		program := filepath.Join(dir, "opencode")
		if err := os.WriteFile(program, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":/usr/bin:/bin")
		if stats := collectOpenCode(dayOf(time.Now())); stats == nil || stats.Prompts != 7 {
			t.Errorf("%s: stats = %+v, want 7 prompts", name, stats)
		}
		if _, err := os.Stat(program + ".shared"); err == nil {
			t.Errorf("%s: opencode was started without --standalone", name)
		}
	}
}
