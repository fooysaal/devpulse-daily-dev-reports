package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Tokens struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	Reasoning int `json:"reasoning"`
	Cache     struct {
		Read  int `json:"read"`
		Write int `json:"write"`
	} `json:"cache"`
}

type period struct {
	start time.Time
	end   time.Time
}

func (p period) contains(t time.Time) bool {
	return !t.Before(p.start) && t.Before(p.end)
}

type AgentStats struct {
	Name     string  `json:"name"`
	Sessions int     `json:"sessions"`
	Prompts  int     `json:"prompts"`
	Tokens   Tokens  `json:"tokens"`
	Cost     float64 `json:"cost,omitempty"`
	Note     string  `json:"note,omitempty"`
}

func (a *AgentStats) addTokens(t Tokens) {
	a.Tokens.Input += t.Input
	a.Tokens.Output += t.Output
	a.Tokens.Reasoning += t.Reasoning
	a.Tokens.Cache.Read += t.Cache.Read
	a.Tokens.Cache.Write += t.Cache.Write
}

func largerCounts(stored, recounted AgentStats) AgentStats {
	larger := recounted
	larger.Sessions = max(stored.Sessions, recounted.Sessions)
	larger.Prompts = max(stored.Prompts, recounted.Prompts)
	larger.Cost = max(stored.Cost, recounted.Cost)
	larger.Tokens.Input = max(stored.Tokens.Input, recounted.Tokens.Input)
	larger.Tokens.Output = max(stored.Tokens.Output, recounted.Tokens.Output)
	larger.Tokens.Reasoning = max(stored.Tokens.Reasoning, recounted.Tokens.Reasoning)
	larger.Tokens.Cache.Read = max(stored.Tokens.Cache.Read, recounted.Tokens.Cache.Read)
	larger.Tokens.Cache.Write = max(stored.Tokens.Cache.Write, recounted.Tokens.Cache.Write)
	if stored.Note == "" {
		larger.Note = ""
	}
	return larger
}

func installedAgents() []string {
	home, _ := os.UserHomeDir()
	var names []string
	if _, err := exec.LookPath("opencode"); err == nil {
		names = append(names, "OpenCode")
	}
	if anySubdir(claudeRoots(home), "projects") {
		names = append(names, "Claude Code")
	}
	if anySubdir(codexHomes(home), "sessions", "archived_sessions") {
		names = append(names, "Codex")
	}
	if isDir(filepath.Join(home, ".gemini", "tmp")) {
		names = append(names, "Gemini CLI")
	}
	return names
}

func anySubdir(roots []string, subdirs ...string) bool {
	for _, root := range roots {
		for _, subdir := range subdirs {
			if isDir(filepath.Join(strings.TrimSpace(root), subdir)) {
				return true
			}
		}
	}
	return false
}

func collectAgents(day period) []AgentStats {
	home, _ := os.UserHomeDir()
	agents := []AgentStats{}
	for _, agent := range []*AgentStats{
		collectOpenCode(day),
		collectClaudeCode(claudeRoots(home), day),
		collectCodex(codexHomes(home), day),
		collectGemini(filepath.Join(home, ".gemini", "tmp"), day),
	} {
		if agent != nil && (agent.Sessions > 0 || agent.Prompts > 0 || agent.Note != "") {
			agents = append(agents, *agent)
		}
	}
	return agents
}

func collectOpenCode(day period) *AgentStats {
	if _, err := exec.LookPath("opencode"); err != nil {
		return nil
	}

	if time.Now().Before(day.end) {
		stats := AgentStats{}
		if out, err := runOpenCode("stats", "--days", "0", "--cost", "--json"); err == nil && json.Unmarshal([]byte(out), &stats) == nil {
			stats.Name = "OpenCode"
			return &stats
		}
	}

	// `opencode stats` is undocumented; this experimental endpoint is the documented fallback, and the only one that can report a past day.
	// It rejects an end time in the future.
	end := day.end
	if now := time.Now(); now.Before(end) {
		end = now
	}
	path := fmt.Sprintf("/api/experimental/session/stats?from=%d&to=%d&tools=none", day.start.UnixMilli(), end.UnixMilli())
	var wrapped struct {
		Data *AgentStats `json:"data"`
	}
	if out, err := runOpenCode("api", "get", path); err == nil && json.Unmarshal([]byte(out), &wrapped) == nil && wrapped.Data != nil {
		wrapped.Data.Name = "OpenCode"
		return wrapped.Data
	}

	version, _ := run("", "opencode", "--version")
	return &AgentStats{Name: "OpenCode", Note: "stats unavailable (" + strings.TrimSpace(version) + ")"}
}

// runOpenCode asks for a private server where the installed version has that option, because otherwise opencode starts a shared one that keeps running.
func runOpenCode(args ...string) (string, error) {
	if help, _ := run("", "opencode", "stats", "--help"); strings.Contains(help, "--standalone") {
		args = append(args, "--standalone")
	}
	return run("", "opencode", args...)
}

func claudeRoots(home string) []string {
	if env := os.Getenv("CLAUDE_CONFIG_DIR"); env != "" {
		return strings.Split(env, ",")
	}
	return []string{filepath.Join(home, ".config", "claude"), filepath.Join(home, ".claude")}
}

type claudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

type claudeRecord struct {
	Type        string    `json:"type"`
	Timestamp   time.Time `json:"timestamp"`
	SessionID   string    `json:"sessionId"`
	IsSidechain bool      `json:"isSidechain"`
	IsMeta      bool      `json:"isMeta"`
	IsSummary   bool      `json:"isCompactSummary"`
	Origin      *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   *claudeUsage    `json:"usage"`
	} `json:"message"`
}

func collectClaudeCode(roots []string, day period) *AgentStats {
	var files []string
	installed := false
	for _, root := range roots {
		projects := filepath.Join(strings.TrimSpace(root), "projects")
		if isDir(projects) {
			installed = true
			files = append(files, recentFiles(projects, day.start, ".jsonl")...)
		}
	}
	if !installed {
		return nil
	}

	stats := &AgentStats{Name: "Claude Code"}
	sessions := map[string]bool{}
	usageByMessage := map[string]claudeUsage{}
	for _, path := range files {
		readLines(path, func(line []byte) {
			var record claudeRecord
			if json.Unmarshal(line, &record) != nil || !day.contains(record.Timestamp) {
				return
			}
			switch record.Type {
			case "assistant":
				if record.Message.Usage != nil && record.Message.ID != "" {
					usageByMessage[record.Message.ID] = *record.Message.Usage
					sessions[record.SessionID] = true
				}
			case "user":
				if isClaudePrompt(record) {
					stats.Prompts++
					sessions[record.SessionID] = true
				}
			}
		})
	}

	stats.Sessions = len(sessions)
	for _, usage := range usageByMessage {
		var tokens Tokens
		tokens.Input = usage.InputTokens
		tokens.Output = usage.OutputTokens
		tokens.Cache.Read = usage.CacheReadInputTokens
		tokens.Cache.Write = usage.CacheCreationInputTokens
		stats.addTokens(tokens)
	}
	return stats
}

func isClaudePrompt(record claudeRecord) bool {
	if record.IsSidechain || record.IsMeta || record.IsSummary {
		return false
	}
	if record.Origin != nil {
		return record.Origin.Kind == "human"
	}
	// Transcripts from before `origin` existed: typed prompts are plain strings, tool results are block arrays,
	// and slash commands or injected context are strings wrapped in tags like <command-name>.
	content := record.Message.Content
	return len(content) > 1 && content[0] == '"' && content[1] != '<'
}

func codexHomes(home string) []string {
	if env := os.Getenv("CODEX_HOME"); env != "" {
		return strings.Split(env, ",")
	}
	return []string{filepath.Join(home, ".codex")}
}

type codexUsage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens"`
}

type codexRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type string `json:"type"`
		Info *struct {
			TotalTokenUsage *codexUsage `json:"total_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

func collectCodex(homes []string, day period) *AgentStats {
	var files []string
	installed := false
	for _, home := range homes {
		home = strings.TrimSpace(home)
		for _, dir := range []string{"sessions", "archived_sessions"} {
			if isDir(filepath.Join(home, dir)) {
				installed = true
				files = append(files, recentFiles(filepath.Join(home, dir), day.start, ".jsonl")...)
			}
		}
	}
	if !installed {
		return nil
	}

	stats := &AgentStats{Name: "Codex"}
	for _, path := range files {
		// ponytail: today's usage = last cumulative total minus the last total before midnight; ccusage also patches remote-compaction gaps if this undercounts
		var beforeToday, latest codexUsage
		prompts := 0
		readLines(path, func(line []byte) {
			var record codexRecord
			if json.Unmarshal(line, &record) != nil || record.Type != "event_msg" || !record.Timestamp.Before(day.end) {
				return
			}
			switch record.Payload.Type {
			case "user_message":
				if day.contains(record.Timestamp) {
					prompts++
				}
			case "token_count":
				if record.Payload.Info == nil || record.Payload.Info.TotalTokenUsage == nil {
					return
				}
				if record.Timestamp.Before(day.start) {
					beforeToday = *record.Payload.Info.TotalTokenUsage
				} else {
					latest = *record.Payload.Info.TotalTokenUsage
				}
			}
		})

		var tokens Tokens
		if latest.InputTokens > 0 || latest.OutputTokens > 0 {
			input := max(latest.InputTokens-beforeToday.InputTokens, 0)
			cached := min(max(latest.CachedInputTokens-beforeToday.CachedInputTokens, 0), input)
			tokens.Input = input - cached
			tokens.Cache.Read = cached
			tokens.Output = max(latest.OutputTokens-beforeToday.OutputTokens, 0)
			tokens.Reasoning = max(latest.ReasoningOutputTokens-beforeToday.ReasoningOutputTokens, 0)
		}
		if prompts == 0 && tokens == (Tokens{}) {
			continue
		}
		stats.Sessions++
		stats.Prompts += prompts
		stats.addTokens(tokens)
	}
	return stats
}

type geminiMessage struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Tokens    *struct {
		Input    int `json:"input"`
		Output   int `json:"output"`
		Cached   int `json:"cached"`
		Thoughts int `json:"thoughts"`
	} `json:"tokens"`
}

func collectGemini(tmpDir string, day period) *AgentStats {
	if !isDir(tmpDir) {
		return nil
	}

	stats := &AgentStats{Name: "Gemini CLI"}
	for _, path := range recentFiles(tmpDir, day.start, ".jsonl", ".json") {
		if !strings.Contains(filepath.ToSlash(path), "/chats/") {
			continue
		}
		isSubagent := filepath.Base(filepath.Dir(path)) != "chats"

		// ponytail: ignores $rewindTo/$patch records, so rewound turns still count; replay them if numbers drift
		active := false
		for _, message := range geminiMessages(path) {
			if !day.contains(message.Timestamp) {
				continue
			}
			switch {
			case message.Type == "user" && !isSubagent:
				stats.Prompts++
				active = true
			case message.Type == "gemini" && message.Tokens != nil:
				var tokens Tokens
				cached := min(message.Tokens.Cached, message.Tokens.Input)
				tokens.Input = message.Tokens.Input - cached
				tokens.Cache.Read = cached
				tokens.Output = message.Tokens.Output
				tokens.Reasoning = message.Tokens.Thoughts
				stats.addTokens(tokens)
				active = true
			}
		}
		if active && !isSubagent {
			stats.Sessions++
		}
	}
	return stats
}

func geminiMessages(path string) map[string]geminiMessage {
	messages := map[string]geminiMessage{}
	keep := func(message geminiMessage) {
		if message.ID != "" {
			messages[message.ID] = message
		}
	}
	if strings.HasSuffix(path, ".json") {
		var legacy struct {
			Messages []geminiMessage `json:"messages"`
		}
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &legacy) == nil {
			for _, message := range legacy.Messages {
				keep(message)
			}
		}
		return messages
	}
	readLines(path, func(line []byte) {
		var message geminiMessage
		if json.Unmarshal(line, &message) == nil {
			keep(message)
		}
	})
	return messages
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func recentFiles(root string, since time.Time, extensions ...string) []string {
	var files []string
	filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		for _, extension := range extensions {
			if strings.HasSuffix(path, extension) {
				if info, err := entry.Info(); err == nil && !info.ModTime().Before(since) {
					files = append(files, path)
				}
				return nil
			}
		}
		return nil
	})
	return files
}

func readLines(path string, handle func(line []byte)) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			handle(line)
		}
		if err != nil {
			return
		}
	}
}
