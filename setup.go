package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	installScriptURL     = "https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.sh"
	installPowerShellURL = "https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.ps1"
)

var (
	input = bufio.NewReader(os.Stdin)
	// PowerShell ends a quoted string at curly single quotes too, as in O’Brien.
	powershellQuotes = regexp.MustCompile(`['‘’‚‛]`)
)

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

func setup(config Config, configPath string, joinRequested bool) error {
	if !joinRequested && config.sendsReports() && !config.hostsTeam() {
		fmt.Println("This computer already sends reports to", config.Server)
		answer := ask("Create a separate team dashboard on this computer too? y/n", "n")
		if !strings.HasPrefix(strings.ToLower(answer), "y") {
			err := setupDev(config, configPath)
			if errors.Is(err, errAccessRemoved) {
				return fmt.Errorf("%w\nThis computer still has the settings from an earlier setup. Your manager's new command replaces them, so there is nothing to remove first", err)
			}
			return err
		}
	}
	if joinRequested {
		if config.hostsTeam() {
			if err := keepOrRemoveTeam(&config, configPath); err != nil {
				return err
			}
		}
		return setupDev(config, configPath)
	}
	if err := setupManager(&config, configPath); err != nil || !config.sendsReports() {
		return err
	}
	fmt.Println()
	err := setupDev(config, configPath)
	if errors.Is(err, errAccessRemoved) {
		fmt.Println("This computer was removed from the team as a dev, so it no longer sends reports.")
		return startDevDashboard(config, configPath)
	}
	return err
}

func keepOrRemoveTeam(config *Config, configPath string) error {
	if !config.reportsToOwnTeam() {
		fmt.Printf("This computer already has its own team dashboard, with %s.\n", countOf(len(config.Tokens), "dev", "devs"))
		fmt.Println("Removing it deletes its logins and dev list. Saved reports stay.")
		if strings.HasPrefix(strings.ToLower(ask("Keep that dashboard? y/n", "y")), "n") {
			return removeTeam(config, configPath)
		}
	}
	if err := startTeamDashboard(*config, configPath); err != nil {
		fmt.Println("The team dashboard on this computer isn't running:", err)
		fmt.Print("Your own reports don't need it, so setup continues.\n\n")
	}
	return nil
}

func removeTeam(config *Config, configPath string) error {
	if err := removeBackgroundJob("devpulse-serve", "serve"); err != nil {
		return err
	}
	reports := expandHome(firstNonEmpty(config.DataDir, defaultDataDir("reports")))
	config.forgetTeam()
	err := updateConfig(configPath, func(current *Config) error {
		current.forgetTeam()
		return nil
	})
	if err == nil {
		fmt.Printf("Removed the team dashboard. Reports it received are still in %s.\n\n", reports)
	}
	return err
}

func startTeamDashboard(config Config, configPath string) error {
	if err := startInBackground("devpulse-serve", "serve", configPath, config.teamURL()); err != nil {
		return fmt.Errorf("%w\nStart it yourself to see what's wrong: devpulse serve", err)
	}
	return nil
}

func startDevDashboard(config Config, configPath string) error {
	if err := startInBackground("devpulse-dev", "dev", configPath, config.devURL()); err != nil {
		return fmt.Errorf("%w\nStart it yourself to see what's wrong: devpulse dev", err)
	}
	return nil
}

func setupManager(config *Config, configPath string) error {
	if config.hostsTeam() {
		fmt.Printf("devpulse %s: updating the team dashboard on this computer.\n", version)
	} else {
		fmt.Printf("devpulse %s: let's create your team dashboard.\n", version)
	}
	fmt.Println("Joining a team as a dev instead? Press Ctrl+C and run the command your manager sent you.")
	fmt.Println("Choose the login you'll use to open it.")
	if err := hashOldLogin(config); err != nil {
		return err
	}
	name, err := askLogin(config)
	if err != nil {
		return err
	}
	if config.Listen, err = chooseTeamAddress(*config, configPath); err != nil {
		return err
	}
	if config.reportsToOwnTeam() {
		config.Server = config.teamURL()
	}
	err = updateConfig(configPath, func(current *Config) error {
		if err := hashOldLogin(current); err != nil {
			return err
		}
		if current.Managers == nil {
			current.Managers = map[string]string{}
		}
		current.Managers[name] = config.Managers[name]
		current.Listen, current.Server = config.Listen, config.Server
		current.DataDir = firstNonEmpty(current.DataDir, defaultDataDir("reports"))
		return nil
	})
	if err != nil {
		return err
	}

	fmt.Println("\nStarting the dashboard...")
	host, port := listenHost(config.Listen), listenPort(config.Listen)
	local := config.teamURL()
	if err := startTeamDashboard(*config, configPath); err != nil {
		return err
	}

	fmt.Printf("\nYour dashboard is ready: %s\n", local)
	if host == "" {
		fmt.Printf("From other computers on your network: http://%s\n", net.JoinHostPort(lanIP(), port))
		fmt.Printf("If other computers can't open it, allow TCP port %s in this computer's firewall.\n", port)
	}
	fmt.Printf("Log in as %s, then add your team on the Team page.\n", name)
	startTrayIcon(configPath)
	openBrowser(local)
	return nil
}

func chooseTeamAddress(config Config, configPath string) (string, error) {
	address := firstNonEmpty(config.Listen, defaultListen)
	if checkServer(config.teamURL(), configPath) == nil {
		return address, nil
	}
	// rc3 doesn't answer that check, so stop our own job before blaming another program.
	if err := removeBackgroundJob("devpulse-serve", "serve"); err != nil {
		return "", err
	}
	host, usualPort, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	port := usualPort
	for attempt := 0; ; attempt++ {
		problem := portProblem(net.JoinHostPort(host, port))
		if problem == nil {
			break
		}
		suggested := nextTeamPort(host)
		if suggested == "" {
			return "", fmt.Errorf("the dashboard can't use the address %s: %w\nChange \"listen\" in %s, then run devpulse setup again", address, problem, configPath)
		}
		if attempt == 3 {
			return "", errors.New("no usable port was chosen; run devpulse setup to try again")
		}
		fmt.Printf("  Port %s can't be used: %v\n", port, problem)
		port = strings.TrimPrefix(ask("  Port for the dashboard", suggested), ":")
	}
	if port != usualPort && len(config.Tokens) > 0 {
		fmt.Printf("  Devs you already added still send to port %s. Send them their new command from the Team page.\n", usualPort)
	}
	return net.JoinHostPort(host, port), nil
}

// nextTeamPort starts after 7778, which each dev's own dashboard uses.
func nextTeamPort(host string) string {
	for candidate := 7779; candidate < 7799; candidate++ {
		port := strconv.Itoa(candidate)
		if portProblem(net.JoinHostPort(host, port)) == nil {
			return port
		}
	}
	return ""
}

func portProblem(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
		return errors.New("a port is a number from 1 to 65535")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	listener.Close()
	// Windows and macOS let two programs share a port on different addresses, so also check that nobody answers.
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), time.Second)
	if err != nil {
		return nil
	}
	conn.Close()
	return errors.New("another program is already using it")
}

func askLogin(config *Config) (string, error) {
	suggested := "admin"
	if names := sortedKeys(config.Managers); len(names) > 0 {
		suggested = names[0]
	}
	name := ask("  Login name", suggested)
	current, exists := config.Managers[name]
	if !exists {
		if err := checkNewName(name, config.Managers); err != nil {
			return "", err
		}
	}
	for attempt := 0; attempt < 3; attempt++ {
		question := fmt.Sprintf("  Password (at least %d characters)", minPasswordChars)
		if exists {
			question += ", or Enter to keep the current one"
		}
		password := ask(question, "")
		if password == "" && current != "" {
			return name, nil
		}
		err := checkPassword(password)
		if err == nil {
			return name, setManagerPassword(config, name, password)
		}
		fmt.Println("  " + err.Error())
	}
	return "", errors.New("no password was set; run devpulse setup to try again")
}

func setupDev(config Config, configPath string) error {
	if !config.sendsReports() {
		return errors.New("the setup command is incomplete; copy the whole command from your manager")
	}
	config.Name = firstNonEmpty(config.Name, gitUserName(), currentUserName())
	config.GitHub = firstNonEmpty(config.GitHub, githubLogin())
	config.Machine = firstNonEmpty(config.Machine, machineID())
	usualAddress := firstNonEmpty(config.DevListen, devAddress)
	config.DevListen = chooseDevAddress(config.DevListen, configPath)

	fmt.Printf("devpulse %s: setting up %s.\n", version, config.Name)
	if config.DevListen != usualAddress {
		fmt.Printf("Port %s is already in use, so your dashboard uses port %s.\n", listenPort(usualAddress), listenPort(config.DevListen))
	}
	if agents := installedAgents(); len(agents) > 0 {
		fmt.Println("Coding agents found:", strings.Join(agents, ", "))
	} else {
		fmt.Println("No supported coding agent found yet. Git activity is still reported.")
	}

	fmt.Printf("Sending your first report to %s...\n\n", config.Server)
	report, err := syncReports(config, defaultDataDir("my-reports"), time.Now())
	if errors.Is(err, errAccessRemoved) {
		return err
	}
	saveErr := updateConfig(configPath, func(current *Config) error {
		current.Name, current.GitHub, current.Server, current.Token = config.Name, config.GitHub, config.Server, config.Token
		current.Machine, current.DevListen = config.Machine, config.DevListen
		return nil
	})
	if saveErr != nil {
		return saveErr
	}
	fmt.Print(formatReport(report))
	if err != nil {
		fmt.Println("\nCouldn't send it yet:", err)
		fmt.Println("It's saved and will be sent automatically once the team dashboard can be reached.")
	}

	local := config.devURL()
	if err := startDevDashboard(config, configPath); err != nil {
		return err
	}
	fmt.Printf("\nYou're all set. Your dashboard: %s\nIt syncs every %d minutes while this computer is on.\n", local, int(syncInterval.Minutes()))
	startTrayIcon(configPath)
	openBrowser(local)
	return nil
}

// machineID stays the same when devpulse is reinstalled, so a computer isn't counted twice.
func machineID() string {
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	return fmt.Sprintf("%x", sha256.Sum256([]byte(host+"\n"+home)))[:12]
}

// chooseDevAddress moves to the next port when someone else on a shared computer already uses the usual one.
func chooseDevAddress(current, configPath string) string {
	preferred := firstNonEmpty(current, devAddress)
	host, port, _ := net.SplitHostPort(preferred)
	first, err := strconv.Atoi(port)
	if err != nil {
		return devAddress
	}
	for candidate := first; candidate < first+20; candidate++ {
		address := net.JoinHostPort(host, strconv.Itoa(candidate))
		if portProblem(address) == nil || checkServer("http://"+address, configPath) == nil {
			return address
		}
	}
	return preferred
}

func startInBackground(jobName, command, configPath, address string) error {
	absoluteConfig, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	if err := installBackgroundJob(jobName, command, absoluteConfig); err != nil {
		return fmt.Errorf("could not start it in the background: %w", err)
	}
	if err := waitForServer(address, absoluteConfig); err != nil {
		return fmt.Errorf("the dashboard did not start: %w", err)
	}
	return nil
}

func startTrayIcon(configPath string) {
	if !hasDesktop() || runtime.GOOS == "darwin" {
		return
	}
	absoluteConfig, err := filepath.Abs(configPath)
	if err == nil {
		err = installBackgroundJob("devpulse-tray", "tray", absoluteConfig)
	}
	if err != nil {
		fmt.Println("The tray icon couldn't be started, but everything else works:", err)
		return
	}
	fmt.Println("The devpulse icon is in your system tray.")
}

func hasDesktop() bool {
	return runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

func openBrowser(address string) {
	if !hasDesktop() {
		return
	}
	switch runtime.GOOS {
	case "linux":
		exec.Command("xdg-open", address).Start()
	case "darwin":
		exec.Command("open", address).Start()
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	}
}

func normalizeServer(address string) string {
	address = strings.TrimRight(strings.TrimSpace(address), "/")
	if address == "" {
		return ""
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || parsed.Port() != "" || parsed.Hostname() == "" {
		return address
	}
	parsed.Host = net.JoinHostPort(parsed.Hostname(), defaultTeamPort)
	return parsed.String()
}

func checkServer(server, configPath string) error {
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(server + "/health")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 256))
	if err != nil {
		return err
	}
	if string(answer) != instanceID(configPath) {
		return fmt.Errorf("another program is already using %s", server)
	}
	return nil
}

func waitForServer(server, configPath string) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = checkServer(server, configPath); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return err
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
	return defaultTeamPort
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
	return "'" + powershellQuotes.ReplaceAllString(text, "$0$0") + "'"
}

func runCommand(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func installBackgroundJob(name, command, configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "linux":
		return installSystemdService(name, exe, command, configPath)
	case "darwin":
		return installLaunchdAgent(name, exe, command, configPath)
	case "windows":
		return installStartupScript(name, exe, command, configPath)
	}
	return fmt.Errorf("automatic start isn't supported on %s", runtime.GOOS)
}

func systemdQuote(text string) string {
	text = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(text)
	return `"` + text + `"`
}

func installSystemdService(name, exe, command, configPath string) error {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(configDir, "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return err
	}
	if command == "dev" {
		removeOldDailyTimer(unitDir)
	}

	dependencies, restart, startWith := "", "always", "default.target"
	if command == "tray" {
		// The icon lives and dies with the desktop session, and Quit in its menu must not bring it back.
		dependencies, restart, startWith = "PartOf=graphical-session.target\nAfter=graphical-session.target\n", "on-failure", "graphical-session.target"
	}
	// Services start with a minimal PATH; keep the user's so opencode, git and gh are found.
	service := fmt.Sprintf("[Unit]\nDescription=%s\n%s\n[Service]\nEnvironment=%s\nExecStart=%s %s -config %s\nRestart=%s\nRestartSec=5\n\n[Install]\nWantedBy=%s\n",
		name, dependencies, systemdQuote("PATH="+os.Getenv("PATH")), systemdQuote(exe), command, systemdQuote(configPath), restart, startWith)
	unit := name + ".service"
	if err := os.WriteFile(filepath.Join(unitDir, unit), []byte(service), 0o644); err != nil {
		return err
	}
	for _, step := range [][]string{{"daemon-reload"}, {"enable", unit}, {"restart", unit}} {
		if err := runCommand("systemctl", append([]string{"--user"}, step...)...); err != nil {
			return err
		}
	}
	if command == "tray" {
		return nil
	}
	if err := runCommand("loginctl", "enable-linger"); err != nil {
		fmt.Println("  Note: it stops when you log out. To keep it running, ask an admin to run: sudo loginctl enable-linger", currentUserName())
	}
	return nil
}

func removeOldDailyTimer(unitDir string) {
	timer := filepath.Join(unitDir, "devpulse.timer")
	if _, err := os.Stat(timer); err != nil {
		return
	}
	exec.Command("systemctl", "--user", "disable", "--now", "devpulse.timer").Run()
	os.Remove(timer)
	os.Remove(filepath.Join(unitDir, "devpulse.service"))
}

func plistString(text string) string {
	var escaped strings.Builder
	xml.EscapeText(&escaped, []byte(text))
	return "<string>" + escaped.String() + "</string>"
}

func installLaunchdAgent(name, exe, command, configPath string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	agentsDir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if command == "dev" {
		removeOldDailyAgent(agentsDir, domain)
	}

	label := "local." + name
	path := filepath.Join(agentsDir, label+".plist")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key>` + plistString(label) + `
<key>ProgramArguments</key><array>` + plistString(exe) + plistString(command) + plistString("-config") + plistString(configPath) + `</array>
<key>EnvironmentVariables</key><dict><key>PATH</key>` + plistString(os.Getenv("PATH")) + `</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
`
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return err
	}
	stopLaunchdAgent(domain, path)
	return runCommand("launchctl", "bootstrap", domain, path)
}

func removeOldDailyAgent(agentsDir, domain string) {
	oldDaily := filepath.Join(agentsDir, "local.devpulse.plist")
	if _, err := os.Stat(oldDaily); err != nil {
		return
	}
	stopLaunchdAgent(domain, oldDaily)
	os.Remove(oldDaily)
}

func stopLaunchdAgent(domain, path string) {
	exec.Command("launchctl", "bootout", domain, path).Run()
}

// installStartupScript uses the Startup folder because a logon task can need an administrator,
// and a script because starting the exe directly would leave a console window open.
func installStartupScript(name, exe, command, configPath string) error {
	startupDir, err := windowsStartupDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(startupDir, 0o755); err != nil {
		return err
	}
	stopWindowsJob(name, command)

	path := filepath.Join(startupDir, name+".vbs")
	if err := os.WriteFile(path, utf16File(startupScript(exe, command, configPath)), 0o644); err != nil {
		return err
	}
	return runCommand("wscript", path)
}

func windowsStartupDir() (string, error) {
	configDir, err := os.UserConfigDir()
	return filepath.Join(configDir, "Microsoft", "Windows", "Start Menu", "Programs", "Startup"), err
}

func stopWindowsJob(name, command string) {
	oldTask := name
	if command == "dev" {
		oldTask = "devpulse"
	}
	exec.Command("schtasks", "/delete", "/f", "/tn", oldTask).Run()
	stopRunning := fmt.Sprintf("Get-CimInstance Win32_Process -Filter \"Name='devpulse.exe'\" | Where-Object { $_.ProcessId -ne %d -and $_.CommandLine -like '* %s -config *' } | ForEach-Object { Stop-Process -Force -Id $_.ProcessId }", os.Getpid(), command)
	exec.Command("powershell", "-NoProfile", "-Command", stopRunning).Run()
}

func startupScript(exe, command, configPath string) string {
	return fmt.Sprintf("CreateObject(\"WScript.Shell\").Run \"\"\"%s\"\" %s -config \"\"%s\"\"\", 0, False\r\n", exe, command, configPath)
}

// utf16File encodes text the way Windows Script Host needs to read paths with non-English letters.
func utf16File(text string) []byte {
	encoded := []byte{0xFF, 0xFE}
	for _, unit := range utf16.Encode([]rune(text)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, unit)
	}
	return encoded
}
