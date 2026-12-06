package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	installScriptURL     = "https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.sh"
	installPowerShellURL = "https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.ps1"
)

var input = bufio.NewReader(os.Stdin)

func readAnswer() string {
	line, _ := input.ReadString('\n')
	return strings.TrimSpace(line)
}

func ask(question, fallback string) string {
	if fallback != "" {
		fmt.Printf("%s [%s]: ", question, fallback)
	} else {
		fmt.Printf("%s: ", question)
	}
	if answer := readAnswer(); answer != "" {
		return answer
	}
	return fallback
}

func confirm(question string, fallback bool) bool {
	hint := "y/N"
	if fallback {
		hint = "Y/n"
	}
	fmt.Printf("%s [%s]: ", question, hint)
	answer := strings.ToLower(readAnswer())
	if answer == "" {
		return fallback
	}
	return strings.HasPrefix(answer, "y")
}

func setup(config Config, configPath string) error {
	fmt.Printf("devpulse %s setup. Press Enter to accept the value in [brackets].\n\n", version)
	if agents := installedAgents(); len(agents) > 0 {
		fmt.Println("Coding agents found:", strings.Join(agents, ", "))
	} else {
		fmt.Println("No supported coding agent found yet (OpenCode, Claude Code, Codex, Gemini CLI). Git activity is still reported.")
	}
	fmt.Println()

	isManager := confirm("Run the team dashboard on this machine (manager/lead)?", len(config.Tokens) > 0)
	if isManager {
		setupManager(&config)
	}
	isDev := confirm("Send your own daily report from this machine?", true)
	if isDev {
		if err := setupDev(&config, isManager); err != nil {
			return err
		}
	}
	if !isManager && !isDev {
		return errors.New("nothing to set up")
	}

	if err := saveConfig(configPath, config); err != nil {
		return err
	}
	fmt.Println("\nSaved", configPath)

	if isManager {
		finishManager(config, configPath)
	}
	if isDev {
		finishDev(config, configPath)
	}
	return nil
}

func setupManager(config *Config) {
	fmt.Println("\nTeam dashboard")
	config.Listen = ask("  Listen address", firstNonEmpty(config.Listen, ":7777"))
	config.DataDir = expandHome(ask("  Reports folder", firstNonEmpty(config.DataDir, defaultDataDir())))
	config.DashboardUser = ask("  Dashboard login name", firstNonEmpty(config.DashboardUser, "lead"))
	config.DashboardPassword = ask("  Dashboard password", firstNonEmpty(config.DashboardPassword, randomSecret(8)))
	if config.GitHubToken != "" {
		config.GitHubToken = firstNonEmpty(ask("  GitHub token for PR counts (Enter keeps the current one)", ""), config.GitHubToken)
	} else {
		config.GitHubToken = ask("  GitHub token for PR counts (optional, read-only)", "")
	}

	if config.Tokens == nil {
		config.Tokens = map[string]string{}
	}
	if len(config.Tokens) > 0 {
		fmt.Println("  Devs already added:", strings.Join(sortedKeys(config.Tokens), ", "))
	}
	for {
		name := ask("  Add a dev by name (Enter when done)", "")
		if name == "" {
			return
		}
		if _, exists := config.Tokens[name]; exists {
			fmt.Println("  already added")
			continue
		}
		config.Tokens[name] = randomSecret(24)
	}
}

func setupDev(config *Config, isManager bool) error {
	fmt.Println("\nYour daily report")
	previousName := config.Name
	config.Name = ask("  Your name", firstNonEmpty(config.Name, gitUserName(), currentUserName()))
	config.GitHub = ask("  GitHub username, for PR counts (optional)", firstNonEmpty(config.GitHub, githubLogin()))

	if isManager {
		if previousToken := config.Tokens[previousName]; previousName != config.Name && previousToken != "" && previousToken == config.Token {
			delete(config.Tokens, previousName)
			if config.Tokens[config.Name] == "" {
				config.Tokens[config.Name] = previousToken
			}
		}
		if config.Tokens[config.Name] == "" {
			config.Tokens[config.Name] = randomSecret(24)
		}
		config.Token = config.Tokens[config.Name]
		config.Server = "http://" + net.JoinHostPort(firstNonEmpty(listenHost(config.Listen), "127.0.0.1"), listenPort(config.Listen))
	} else {
		suggested := config.Server
		if suggested == "" {
			fmt.Print("  Looking for the team dashboard on your network... ")
			suggested = discoverServer(2 * time.Second)
			fmt.Println(firstNonEmpty(suggested, "not found"))
		}
		config.Server = ask("  Dashboard address (from your manager)", suggested)
		config.Token = ask("  Your token (from your manager)", config.Token)
		if config.Server == "" || config.Token == "" {
			return errors.New("the dashboard address and your token are required; ask your manager for them")
		}
	}

	suggestedRoots := config.Roots
	if len(suggestedRoots) == 0 {
		suggestedRoots = detectRepoRoots()
	}
	config.Roots = splitList(ask("  Folders with your git repos (comma-separated)", strings.Join(suggestedRoots, ", ")))
	fmt.Printf("  %d git repos found\n", len(findRepos(config.Roots)))
	return nil
}

func finishManager(config Config, configPath string) {
	port := listenPort(config.Listen)
	if confirm("\nStart the dashboard now and keep it running after reboots?", true) {
		if err := installBackgroundJob("devpulse-serve", []string{"serve", "-config", configPath}, ""); err != nil {
			fmt.Println("  Could not set that up:", err)
			fmt.Println("  Start it yourself with: devpulse serve")
		} else {
			fmt.Println("  Dashboard is running.")
		}
	}

	host := listenHost(config.Listen)
	server := "http://" + net.JoinHostPort(firstNonEmpty(host, lanIP()), port)
	fmt.Printf("\nDashboard: %s  (login %s / %s)\n", server, config.DashboardUser, config.DashboardPassword)
	if host == "" {
		fmt.Printf("If a firewall is on, allow TCP port %s and UDP port %d (Ubuntu: sudo ufw allow %s/tcp && sudo ufw allow %d/udp).\n", port, discoveryPort, port, discoveryPort)
	} else {
		fmt.Printf("If a firewall is on, allow TCP port %s (Ubuntu: sudo ufw allow %s/tcp).\n", port, port)
	}

	fmt.Println("\nSend each dev their own setup command:")
	for _, name := range sortedKeys(config.Tokens) {
		if name == config.Name && config.Token == config.Tokens[name] {
			continue
		}
		token := config.Tokens[name]
		fmt.Printf("\n%s\n  Linux/macOS: curl -fsSL %s | sh -s -- -name %s -token %s -server %s\n  Windows:     & ([scriptblock]::Create((irm %s))) -Name %s -Token %s -Server %s\n",
			name, installScriptURL, shellQuote(name), token, server,
			installPowerShellURL, powershellQuote(name), token, server)
	}
}

func finishDev(config Config, configPath string) {
	at := ask("\nSend your report automatically every weekday at (HH:MM, or \"no\")", "18:00")
	if _, err := time.Parse("15:04", at); err == nil {
		if err := installBackgroundJob("devpulse", []string{"send", "-config", configPath}, at); err != nil {
			fmt.Println("  Could not schedule it:", err)
		} else {
			fmt.Println("  Scheduled for weekdays at", at)
		}
	} else if strings.ToLower(at) != "no" {
		fmt.Println("  Not a valid time, skipping the schedule. Run setup again to add it.")
	}

	if !confirm("Send today's report now to test the connection?", true) {
		return
	}
	report := collect(config, time.Now())
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = send(config, report); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		fmt.Println("  Sending failed:", err)
		fmt.Println("  Check the dashboard address and token, then try: devpulse send")
		return
	}
	fmt.Print("\n", formatReport(report))
	fmt.Println("Sent. You're all set.")
}

func saveConfig(path string, config Config) error {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func discoverServer(timeout time.Duration) string {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return ""
	}
	defer conn.Close()
	for _, broadcast := range broadcastAddresses() {
		conn.WriteTo([]byte(discoveryQuestion), &net.UDPAddr{IP: broadcast, Port: discoveryPort})
	}
	conn.SetReadDeadline(time.Now().Add(timeout))
	buffer := make([]byte, 64)
	n, from, err := conn.ReadFrom(buffer)
	if err != nil {
		return ""
	}
	port, ok := strings.CutPrefix(string(buffer[:n]), discoveryAnswer)
	sender, isUDP := from.(*net.UDPAddr)
	if _, err := strconv.Atoi(port); !ok || !isUDP || err != nil {
		return ""
	}
	return "http://" + net.JoinHostPort(sender.IP.String(), port)
}

func broadcastAddresses() []net.IP {
	addresses := []net.IP{net.IPv4bcast}
	for _, network := range privateNetworks() {
		broadcast := make(net.IP, 4)
		for i := range broadcast {
			broadcast[i] = network.IP[i] | ^network.Mask[i]
		}
		addresses = append(addresses, broadcast)
	}
	return addresses
}

func privateNetworks() []*net.IPNet {
	var networks []*net.IPNet
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && network.IP.IsPrivate() && len(network.Mask) == net.IPv4len {
				networks = append(networks, &net.IPNet{IP: network.IP.To4(), Mask: network.Mask})
			}
		}
	}
	return networks
}

func lanIP() string {
	// Dialing UDP sends nothing; it only asks the OS which local address the default route uses.
	// The target must be a real internet address: tools like lerd bind TEST-NET addresses such as 192.0.2.1 locally.
	if conn, err := net.Dial("udp4", "1.1.1.1:53"); err == nil {
		defer conn.Close()
		if address, ok := conn.LocalAddr().(*net.UDPAddr); ok && address.IP.IsPrivate() {
			return address.IP.String()
		}
	}
	if networks := privateNetworks(); len(networks) > 0 {
		return networks[0].IP.String()
	}
	return "localhost"
}

func listenHost(listen string) string {
	host, _, _ := net.SplitHostPort(listen)
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return ""
	}
	return host
}

func listenPort(listen string) string {
	if _, port, err := net.SplitHostPort(listen); err == nil && port != "" {
		return port
	}
	return "7777"
}

func detectRepoRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	entries, _ := os.ReadDir(home)
	var roots []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && len(findRepos([]string{filepath.Join(home, entry.Name())})) > 0 {
			roots = append(roots, "~/"+entry.Name())
		}
	}
	return roots
}

func gitUserName() string {
	name, _ := run("", "git", "config", "--global", "user.name")
	return strings.TrimSpace(name)
}

func githubLogin() string {
	if _, err := exec.LookPath("gh"); err != nil {
		return ""
	}
	login, _ := run("", "gh", "api", "user", "--jq", ".login")
	return strings.TrimSpace(login)
}

func currentUserName() string {
	current, err := user.Current()
	if err != nil {
		return ""
	}
	_, name, found := strings.Cut(current.Username, `\`)
	if !found {
		name = current.Username
	}
	return name
}

func splitList(text string) []string {
	var items []string
	for _, item := range strings.Split(text, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func randomSecret(bytes int) string {
	buffer := make([]byte, bytes)
	rand.Read(buffer)
	return hex.EncodeToString(buffer)
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func powershellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

func runCommand(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// installBackgroundJob runs devpulse with args every weekday at dailyAt (HH:MM),
// or keeps it running from login onward when dailyAt is empty.
func installBackgroundJob(name string, args []string, dailyAt string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "linux":
		return installSystemdJob(name, exe, args, dailyAt)
	case "darwin":
		return installLaunchdJob(name, exe, args, dailyAt)
	case "windows":
		return installScheduledTask(name, exe, args, dailyAt)
	}
	return fmt.Errorf("automatic start isn't supported on %s", runtime.GOOS)
}

func systemdQuote(text string) string {
	text = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(text)
	return `"` + text + `"`
}

func installSystemdJob(name, exe string, args []string, dailyAt string) error {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(configDir, "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return err
	}

	command := []string{systemdQuote(exe)}
	for _, arg := range args {
		command = append(command, systemdQuote(arg))
	}
	// Timers and services start with a minimal PATH; keep the user's so opencode, git and gh are found.
	service := fmt.Sprintf("[Unit]\nDescription=%s\n\n[Service]\nEnvironment=%s\nExecStart=%s\n",
		name, systemdQuote("PATH="+os.Getenv("PATH")), strings.Join(command, " "))

	unit := name + ".service"
	if dailyAt == "" {
		service += "Restart=always\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n"
	} else {
		service += "Type=oneshot\n"
		timer := fmt.Sprintf("[Unit]\nDescription=%s schedule\n\n[Timer]\nOnCalendar=Mon..Fri %s\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n", name, dailyAt)
		if err := os.WriteFile(filepath.Join(unitDir, name+".timer"), []byte(timer), 0o644); err != nil {
			return err
		}
		unit = name + ".timer"
	}
	if err := os.WriteFile(filepath.Join(unitDir, name+".service"), []byte(service), 0o644); err != nil {
		return err
	}

	for _, step := range [][]string{{"daemon-reload"}, {"enable", unit}, {"restart", unit}} {
		if err := runCommand("systemctl", append([]string{"--user"}, step...)...); err != nil {
			return err
		}
	}
	if dailyAt == "" {
		if err := runCommand("loginctl", "enable-linger"); err != nil {
			fmt.Println("  Note: it stops when you log out. To keep it running, ask an admin to run: sudo loginctl enable-linger", currentUserName())
		}
	}
	return nil
}

func plistString(text string) string {
	var escaped strings.Builder
	xml.EscapeText(&escaped, []byte(text))
	return "<string>" + escaped.String() + "</string>"
}

func installLaunchdJob(name, exe string, args []string, dailyAt string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	label := "local." + name
	path := filepath.Join(home, "Library", "LaunchAgents", label+".plist")

	var plist strings.Builder
	plist.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	plist.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	plist.WriteString("<plist version=\"1.0\"><dict>\n<key>Label</key>" + plistString(label) + "\n<key>ProgramArguments</key><array>" + plistString(exe))
	for _, arg := range args {
		plist.WriteString(plistString(arg))
	}
	plist.WriteString("</array>\n<key>EnvironmentVariables</key><dict><key>PATH</key>" + plistString(os.Getenv("PATH")) + "</dict>\n")
	if dailyAt == "" {
		plist.WriteString("<key>RunAtLoad</key><true/>\n<key>KeepAlive</key><true/>\n")
	} else {
		at, err := time.Parse("15:04", dailyAt)
		if err != nil {
			return err
		}
		plist.WriteString("<key>StartCalendarInterval</key><array>")
		for weekday := 1; weekday <= 5; weekday++ {
			fmt.Fprintf(&plist, "<dict><key>Weekday</key><integer>%d</integer><key>Hour</key><integer>%d</integer><key>Minute</key><integer>%d</integer></dict>", weekday, at.Hour(), at.Minute())
		}
		plist.WriteString("</array>\n")
	}
	plist.WriteString("</dict></plist>\n")

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(plist.String()), 0o644); err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	exec.Command("launchctl", "bootout", domain, path).Run()
	return runCommand("launchctl", "bootstrap", domain, path)
}

func installScheduledTask(name, exe string, args []string, dailyAt string) error {
	command := []string{`"` + exe + `"`}
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t") {
			arg = `"` + arg + `"`
		}
		command = append(command, arg)
	}
	create := []string{"/create", "/f", "/tn", name, "/tr", strings.Join(command, " ")}
	if dailyAt == "" {
		if err := runCommand("schtasks", append(create, "/sc", "onlogon")...); err != nil {
			return fmt.Errorf("%w (starting at logon may need an administrator terminal)", err)
		}
		return runCommand("schtasks", "/run", "/tn", name)
	}
	return runCommand("schtasks", append(create, "/sc", "weekly", "/d", "MON,TUE,WED,THU,FRI", "/st", dailyAt)...)
}
