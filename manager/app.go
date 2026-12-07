// @soleil-clems: Manager - Server control, service management, config
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ─── Types ───────────────────────────────────────────────────────

type ServiceStatus struct {
	Name      string `json:"name"`
	Running   bool   `json:"running"`
	Installed bool   `json:"installed"`
	Version   string `json:"version"`
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	Path      string `json:"path"`
	Source    string `json:"source"` // "homebrew", "mamp", "apt", "dnf", "winget", "chocolatey", "system"
}

type ServerStatus struct {
	Running bool   `json:"running"`
	Port    int    `json:"port"`
	PID     int    `json:"pid"`
	Uptime  string `json:"uptime"`
	URL     string `json:"url"`
}

type AppConfig struct {
	Port        int    `json:"port"`
	AutoStart   bool   `json:"autoStart"`
	OpenOnStart bool   `json:"openOnStart"`
	MysqlPort   int    `json:"mysqlPort"`
	PgPort      int    `json:"pgPort"`
	MongoPort   int    `json:"mongoPort"`
	ProjectDir  string `json:"projectDir"`
}

// ─── App ─────────────────────────────────────────────────────────

type App struct {
	ctx         context.Context
	mu          sync.Mutex
	installMu   sync.Mutex
	serverProc  *os.Process
	port        int
	autoStart   bool
	openOnStart bool
	startedAt   time.Time
	configDir   string
	projectDir  string

	mysqlPort int
	pgPort    int
	mongoPort int

	// The socAdmin accounts stay hidden until the computer password is
	// given, then for accountsUnlockTTL.
	accountsMu            sync.Mutex
	accountsUnlockedUntil time.Time
}

func init() {
	ensurePATH()
	initDebugLog()
}

func initDebugLog() {
	home, _ := os.UserHomeDir()
	// init() runs before NewApp creates ~/.socadmin: without this the log is
	// silently lost on a first launch.
	restrictConfigDir(filepath.Join(home, ".socadmin"))
	logPath := filepath.Join(home, ".socadmin", "manager-debug.log")
	// Keep the previous session's log: relaunching after a failure must not
	// erase the trace of it.
	os.Rename(logPath, logPath+".old")
	os.Chmod(logPath+".old", 0600)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return
	}
	log.SetOutput(f)
	log.SetFlags(log.Ltime | log.Lshortfile)
	log.Printf("=== Soca Manager started ===")
	log.Printf("PATH = %s", os.Getenv("PATH"))
	if b := findPackageManager(); b != "" {
		log.Printf("package manager = %s", b)
	}
	log.Printf("mongod = %s", findBin("mongod"))
	log.Printf("pg_ctl = %s", findBin("pg_ctl"))
	log.Printf("mongosh = %s", findBin("mongosh"))
	log.Printf("mysqld = %s", findBin("mysqld"))
}

func ensurePATH() {
	current := os.Getenv("PATH")

	var dirs []string
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		dirs = []string{
			"/opt/homebrew/bin",
			"/opt/homebrew/sbin",
			"/usr/local/bin",
			"/usr/local/sbin",
			filepath.Join(home, ".local/bin"),
		}
	case "linux":
		home, _ := os.UserHomeDir()
		dirs = []string{
			"/usr/local/bin",
			"/usr/local/sbin",
			"/usr/bin",
			"/usr/sbin",
			"/snap/bin",
			filepath.Join(home, ".local/bin"),
			"/home/linuxbrew/.linuxbrew/bin",
		}
	case "windows":
		dirs = []string{
			`C:\Program Files\PostgreSQL\17\bin`,
			`C:\Program Files\PostgreSQL\16\bin`,
			`C:\Program Files\MySQL\MySQL Server 8.4\bin`,
			`C:\Program Files\MySQL\MySQL Server 8.0\bin`,
			`C:\Program Files\MongoDB\Server\8.0\bin`,
			`C:\Program Files\MongoDB\Server\7.0\bin`,
			`C:\ProgramData\chocolatey\bin`,
		}
	}

	for _, d := range dirs {
		if !strings.Contains(current, d) {
			if _, err := os.Stat(d); err == nil {
				current = current + string(os.PathListSeparator) + d
			}
		}
	}
	os.Setenv("PATH", current)
}

func NewApp() *App {
	home, _ := os.UserHomeDir()
	configDir := filepath.Join(home, ".socadmin")
	restrictConfigDir(configDir)

	a := &App{
		port:        8080,
		autoStart:   false,
		openOnStart: true,
		configDir:   configDir,
		mysqlPort:   3306,
		pgPort:      5432,
		mongoPort:   27017,
	}
	a.loadConfig()

	if a.projectDir == "" {
		a.projectDir = detectProjectDir()
		if a.projectDir != "" {
			a.saveConfig()
		}
	}

	return a
}

func detectProjectDir() string {
	execPath, _ := os.Executable()
	execDir := filepath.Dir(execPath)
	cwd, _ := os.Getwd()

	candidates := []string{
		filepath.Join(execDir, "..", "..", "..", "..", ".."), // .app bundle (macOS)
		filepath.Join(execDir, ".."),                        // manager/ dir
		cwd,
		filepath.Join(cwd, ".."),
	}

	for _, c := range candidates {
		abs, _ := filepath.Abs(c)
		if _, err := os.Stat(filepath.Join(abs, "main.go")); err == nil {
			if _, err := os.Stat(filepath.Join(abs, "core")); err == nil {
				return abs
			}
		}
	}
	return ""
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if a.autoStart {
		go func() {
			time.Sleep(500 * time.Millisecond)
			a.StartServer()
		}()
	}
}

func (a *App) shutdown(ctx context.Context) {
	a.StopServer()
}

// ─── socAdmin Server control ─────────────────────────────────────

func (a *App) StartServer() ServerStatus {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.serverProc != nil {
		return a.serverStatusLocked()
	}

	if isPortOpen(a.port) {
		// Only an already running socAdmin counts: another program on the
		// port (a web server, a Docker container) must not be shown as
		// "started" nor opened in the browser.
		if isSocAdminOn(a.port) {
			pid := findPIDOnPort(a.port)
			updateTrayServerState(true)
			return ServerStatus{Running: true, Port: a.port, PID: pid, URL: fmt.Sprintf("http://localhost:%d", a.port)}
		}
		// Another program holds the port (a web server, a Docker
		// container): move socAdmin to a free port instead of failing, and
		// keep it so the next start and the browser use the same one.
		free := findFreePort(a.port + 1)
		if free == 0 {
			a.emitError(fmt.Sprintf("Port %d is already used by another program, and no free port was found after it.\nChange the socAdmin port in the settings.", a.port))
			return ServerStatus{Running: false, Port: a.port}
		}
		log.Printf("[server] port %d is used by another program, moving socAdmin to %d", a.port, free)
		a.emitEvent("server:info", fmt.Sprintf("Port %d was already used by another program, so socAdmin now runs on port %d.", a.port, free))
		a.port = free
		a.saveConfig()
	}

	binPath := a.findBinary()
	if binPath == "" {
		a.emitError(fmt.Sprintf("socAdmin binary not found. Run 'make build' in the project root.\nSearched projectDir: %s", a.projectDir))
		return ServerStatus{Running: false, Port: a.port}
	}

	cmd := exec.Command(binPath)
	if a.projectDir != "" {
		cmd.Dir = a.projectDir
	} else {
		cmd.Dir = a.configDir
	}
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("PORT=%d", a.port),
		fmt.Sprintf("DATA_DIR=%s", a.configDir),
		// Local install: no engine detected means none is installed.
		"SOCADMIN_MANAGER=1",
	)
	configureCmdOS(cmd)

	if err := cmd.Start(); err != nil {
		a.emitError("Failed to start socAdmin: " + err.Error())
		return ServerStatus{Running: false, Port: a.port}
	}

	a.serverProc = cmd.Process
	a.startedAt = time.Now()
	updateTrayStarting()

	go func() {
		ready := a.waitForPort(a.port, "server:started", func() {
			updateTrayServerState(true)
			if a.openOnStart {
				a.openBrowserInternal()
			}
		})
		if !ready {
			updateTrayServerState(false)
		}
	}()

	return a.serverStatusLocked()
}

func (a *App) StopServer() ServerStatus {
	a.mu.Lock()

	proc := a.serverProc
	a.serverProc = nil
	a.startedAt = time.Time{}

	a.mu.Unlock()

	if proc != nil {
		proc.Kill()
		proc.Wait()
	}

	if pid := findPIDOnPort(a.port); pid > 0 {
		if p, err := os.FindProcess(pid); err == nil {
			p.Kill()
		}
	}

	updateTrayServerState(false)
	wailsRuntime.EventsEmit(a.ctx, "server:stopped", nil)
	return ServerStatus{Running: false, Port: a.port}
}

func (a *App) GetServerStatus() ServerStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.serverStatusLocked()
}

func (a *App) serverStatusLocked() ServerStatus {
	s := ServerStatus{
		Port: a.port,
		URL:  fmt.Sprintf("http://localhost:%d", a.port),
	}
	if a.serverProc != nil {
		s.Running = true
		s.PID = findPIDOnPort(a.port)
		if !a.startedAt.IsZero() {
			s.Uptime = formatDuration(time.Since(a.startedAt))
		}
	}
	return s
}

// ─── SGBD Service control (delegates to platform) ───────────────

func (a *App) GetAllServices() []ServiceStatus {
	return []ServiceStatus{
		// Server binaries only: a client (mysql, psql, pg_isready, mongosh) on
		// its own does not make the database installed on this machine.
		a.detectService("MySQL", a.mysqlPort, []string{"mysqld", "mariadbd", "mysql.server"}, []string{"--version"}),
		a.detectService("PostgreSQL", a.pgPort, []string{"postgres"}, []string{"--version"}),
		a.detectService("MongoDB", a.mongoPort, []string{"mongod"}, []string{"--version"}),
	}
}

func (a *App) detectService(name string, port int, binaries []string, versionArgs []string) ServiceStatus {
	s := ServiceStatus{Name: name, Port: port}

	for _, bin := range binaries {
		if path := findBin(bin); path != "" {
			s.Installed = true
			s.Path = path
			s.Version = getVersion(path, versionArgs)
			s.Source = detectSourceOS(path)
			break
		}
	}

	// The port alone says nothing about who answers (a Docker container, for
	// one): the platform confirms the local server is the one listening.
	s.Running = s.Installed && isPortOpen(port) && ownsServicePortOS(name, port)
	if s.Running {
		s.PID = findPIDOnPort(port)
	}

	return s
}

func (a *App) StartService(name string) {
	go func() {
		if port := a.servicePort(name); isPortOpen(port) && !ownsServicePortOS(name, port) {
			a.emitError(fmt.Sprintf("Port %d is already used by another program (a Docker container, for example).\nStop it, or give %s another port in the settings.", port, name))
			return
		}
		err := startServiceOS(a, name)
		if err != nil {
			log.Printf("[service] Failed to start %s: %v", name, err)
			if diag := a.diagnoseStartFailure(name); diag != "" {
				a.emitError(diag)
			} else {
				a.emitError(fmt.Sprintf("Failed to start %s: %v", name, err))
			}
			return
		}
		port := a.servicePort(name)
		defaultPort := defaultServicePort(name)
		if a.waitForPortQuiet(port) {
			wailsRuntime.EventsEmit(a.ctx, "service:started", port)
			return
		}
		if defaultPort != port && a.waitForPortQuiet(defaultPort) {
			a.setServicePort(name, defaultPort)
			wailsRuntime.EventsEmit(a.ctx, "service:started", defaultPort)
			return
		}
		if diag := a.diagnoseStartFailure(name); diag != "" {
			a.emitError(diag)
		} else {
			a.emitError(fmt.Sprintf("Port %d not reachable after 60s — %s may have crashed on startup", port, name))
		}
	}()
}

func (a *App) diagnoseStartFailure(name string) string {
	switch name {
	case "MongoDB":
		return diagnoseMongoFailure()
	}
	return ""
}

func diagnoseMongoFailure() string {
	for _, logPath := range []string{
		"/opt/homebrew/var/log/mongodb/mongo.log",
		"/usr/local/var/log/mongodb/mongo.log",
	} {
		data, err := os.ReadFile(logPath)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		limit := 500
		if len(lines) < limit {
			limit = len(lines)
		}
		for i := len(lines) - 1; i >= len(lines)-limit; i-- {
			line := lines[i]
			if strings.Contains(line, "featureCompatibilityVersion") && strings.Contains(line, "UPGRADE PROBLEM") {
				return "MongoDB version mismatch: your data was created with a different MongoDB version.\nClick \"Repair\" to fix this automatically (your data will be preserved)."
			}
			if strings.Contains(line, "Address already in use") {
				return "MongoDB port is already in use by another process."
			}
			if strings.Contains(line, "Permission denied") || strings.Contains(line, "permission denied") {
				return "MongoDB cannot access its data directory — permission denied."
			}
		}
	}
	return ""
}

func defaultServicePort(name string) int {
	switch name {
	case "MySQL":
		return 3306
	case "PostgreSQL":
		return 5432
	case "MongoDB":
		return 27017
	}
	return 0
}

func (a *App) setServicePort(name string, port int) {
	switch name {
	case "MySQL":
		a.mysqlPort = port
	case "PostgreSQL":
		a.pgPort = port
	case "MongoDB":
		a.mongoPort = port
	}
	a.saveConfig()
}

func (a *App) waitForPortQuiet(port int) bool {
	for i := 0; i < 120; i++ {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func (a *App) StopService(name string) {
	go func() {
		err := stopServiceOS(a, name)
		if err != nil {
			log.Printf("[service] Failed to stop %s: %v", name, err)
			a.emitEvent("service:error", fmt.Sprintf("Failed to stop %s: %v", name, err))
			return
		}
		port := a.servicePort(name)
		a.waitForPortClosed(port)
		a.emitEvent("service:stopped", name)
	}()
}

func (a *App) servicePort(name string) int {
	switch name {
	case "MySQL":
		return a.mysqlPort
	case "PostgreSQL":
		return a.pgPort
	case "MongoDB":
		return a.mongoPort
	}
	return 0
}

func (a *App) SetServicePort(name string, port int) error {
	if port < 1024 || port > 65535 {
		return fmt.Errorf("port must be between 1024 and 65535")
	}
	switch name {
	case "MySQL":
		a.mysqlPort = port
	case "PostgreSQL":
		a.pgPort = port
	case "MongoDB":
		a.mongoPort = port
	default:
		return fmt.Errorf("unknown service: %s", name)
	}
	a.saveConfig()
	return nil
}

// ─── Repair ─────────────────────────────────────────────────────

func (a *App) RepairMongoDB() error {
	if isPortOpen(a.mongoPort) {
		return fmt.Errorf("MongoDB is still running — stop it first")
	}
	return repairMongoFCV(a)
}

// ─── Install / Uninstall (delegates to platform) ────────────────

func (a *App) InstallService(name string) {
	go func() {
		a.installMu.Lock()
		defer a.installMu.Unlock()

		a.emitEvent("install:progress", fmt.Sprintf("Installing %s... This may take a few minutes", name))
		err := installServiceOS(a, name)
		if err != nil {
			msg := err.Error()
			log.Printf("[install] %s failed: %s", name, msg)
			a.emitError(fmt.Sprintf("Failed to install %s: %s", name, formatInstallError(msg)))
			return
		}
		ensurePATH()
		if info := postInstallOS(a, name); info != "" {
			// info may hold a generated password: never write it to the log.
			log.Printf("[install] %s: post-install done", name)
			a.emitEvent("install:info", info)
		}
		a.emitEvent("install:done", name)
	}()
}

func (a *App) UninstallService(name string) {
	go func() {
		a.installMu.Lock()
		defer a.installMu.Unlock()

		port := a.servicePort(name)
		if isPortOpen(port) {
			stopServiceOS(a, name)
			a.waitForPortClosed(port)
		}

		log.Printf("[uninstall] %s: starting", name)
		a.emitEvent("uninstall:progress", fmt.Sprintf("Uninstalling %s...", name))
		err := uninstallServiceOS(a, name)
		if err != nil {
			log.Printf("[uninstall] %s failed: %v", name, err)
			a.emitError(fmt.Sprintf("Failed to uninstall %s: %v", name, err))
			return
		}
		// A package manager can report success while the server stays (only a
		// metapackage removed): trust what is on disk, not the exit code.
		for _, s := range a.GetAllServices() {
			if s.Name == name && s.Installed {
				log.Printf("[uninstall] %s: still installed at %s", name, s.Path)
				a.emitError(fmt.Sprintf("Failed to uninstall %s: it is still installed (%s)", name, s.Path))
				return
			}
		}
		log.Printf("[uninstall] %s: done", name)
		a.emitEvent("uninstall:done", name)
	}()
}

// dbAccountUser is the account the Manager creates in MySQL and PostgreSQL
// for socAdmin, so the servers' own admin accounts stay untouched.
const dbAccountUser = "socadmin"

// ResetDBPassword sets a new password on the socadmin account of a database
// (creating the account if needed). An empty password generates one. The
// returned message gives the login to use in socAdmin.
func (a *App) ResetDBPassword(name, password string) (string, error) {
	if password == "" {
		password = randomPassword()
	}
	if strings.ContainsAny(password, "\n\r\x00") {
		return "", fmt.Errorf("the password cannot contain line breaks")
	}
	a.installMu.Lock()
	defer a.installMu.Unlock()
	log.Printf("[password] %s: resetting the %s password", name, dbAccountUser)
	if err := resetDBPasswordOS(a, name, dbAccountUser, password); err != nil {
		log.Printf("[password] %s failed: %v", name, err)
		return "", err
	}
	log.Printf("[password] %s: done", name)
	return dbAccountInfo(name, password), nil
}

func (a *App) CanResetDBPassword() bool {
	return canResetDBPasswordOS()
}

func dbAccountInfo(name, password string) string {
	return fmt.Sprintf("%s login for socAdmin:\nuser: %s\npassword: %s\nKeep it somewhere safe. If you lose it, use \"Reset password\" again.", name, dbAccountUser, password)
}

// randomPassword returns 16 characters without look-alikes (0/O, 1/l/I).
func randomPassword() string {
	const chars = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("socadmin-%d", time.Now().UnixNano())
	}
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

func (a *App) CanInstallServices() bool {
	return canInstallServicesOS()
}

// ─── Version ─────────────────────────────────────────────────────

func (a *App) GetVersion() string {
	return version
}

// ─── Config ──────────────────────────────────────────────────────

func (a *App) GetConfig() AppConfig {
	return AppConfig{
		Port:        a.port,
		AutoStart:   a.autoStart,
		OpenOnStart: a.openOnStart,
		MysqlPort:   a.mysqlPort,
		PgPort:      a.pgPort,
		MongoPort:   a.mongoPort,
		ProjectDir:  a.projectDir,
	}
}

func (a *App) SetPort(port int) error {
	if port < 1024 || port > 65535 {
		return fmt.Errorf("port must be between 1024 and 65535")
	}
	a.mu.Lock()
	if a.serverProc != nil {
		a.mu.Unlock()
		return fmt.Errorf("cannot change port while server is running")
	}
	a.port = port
	a.mu.Unlock()
	a.saveConfig()
	return nil
}

func (a *App) SetAutoStart(enabled bool) {
	a.autoStart = enabled
	a.saveConfig()
}

func (a *App) SetOpenOnStart(enabled bool) {
	a.openOnStart = enabled
	a.saveConfig()
}

func (a *App) SetProjectDir(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "main.go")); err != nil {
		return fmt.Errorf("not a valid socAdmin project directory (main.go not found)")
	}
	a.projectDir = dir
	a.saveConfig()
	return nil
}

// ─── Browser ─────────────────────────────────────────────────────

func (a *App) OpenBrowser() {
	a.openBrowserInternal()
}

func (a *App) openBrowserInternal() {
	url := fmt.Sprintf("http://localhost:%d", a.port)
	switch runtime.GOOS {
	case "darwin":
		exec.Command("open", url).Start()
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		exec.Command("xdg-open", url).Start()
	}
}

// ─── System info ─────────────────────────────────────────────────

func (a *App) GetSystemInfo() map[string]string {
	return map[string]string{
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"goVer":      runtime.Version(),
		"configDir":  a.configDir,
		"projectDir": a.projectDir,
	}
}

func (a *App) GetLogs() string {
	logPath := filepath.Join(a.configDir, "manager-debug.log")
	data, err := os.ReadFile(logPath)
	if err != nil {
		return "No logs available"
	}
	return string(data)
}

// ─── Helpers ─────────────────────────────────────────────────────

func findBin(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range extraSearchPaths {
		full := filepath.Join(dir, name)
		if _, err := os.Stat(full); err == nil {
			return full
		}
		// Windows: also check with .exe
		if runtime.GOOS == "windows" {
			fullExe := full + ".exe"
			if _, err := os.Stat(fullExe); err == nil {
				return fullExe
			}
		}
	}
	return ""
}

func getVersion(path string, args []string) string {
	cmd := exec.Command(path, args...)
	configureCmdOS(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	ver := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(ver, '\n'); idx > 0 {
		ver = ver[:idx]
	}
	return ver
}

func (a *App) findBinary() string {
	bin := binaryName()
	var candidates []string

	if a.projectDir != "" {
		candidates = append(candidates, filepath.Join(a.projectDir, "bin", bin))
	}

	execPath, _ := os.Executable()
	execDir := filepath.Dir(execPath)
	cwd, _ := os.Getwd()

	candidates = append(candidates,
		filepath.Join(execDir, "..", "Resources", bin),
		filepath.Join(execDir, "..", "..", "..", "..", "..", "bin", bin),
		filepath.Join(execDir, "..", "bin", bin),
		filepath.Join(execDir, bin),
		filepath.Join(cwd, "bin", bin),
		filepath.Join(cwd, "..", "bin", bin),
	)

	if p, err := exec.LookPath(bin); err == nil {
		candidates = append(candidates, p)
	}

	for _, c := range candidates {
		abs, _ := filepath.Abs(c)
		if _, err := os.Stat(abs); err == nil {
			return abs
		}
	}
	return ""
}

func findPIDOnPort(port int) int {
	return findPIDOnPortOS(port)
}

func (a *App) waitForPort(port int, event string, onReady func()) bool {
	for i := 0; i < 30; i++ {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if err == nil {
			conn.Close()
			wailsRuntime.EventsEmit(a.ctx, event, port)
			if onReady != nil {
				onReady()
			}
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	a.emitError(fmt.Sprintf("Port %d not reachable after 6s", port))
	return false
}

func (a *App) waitForPortClosed(port int) {
	for i := 0; i < 20; i++ {
		if !isPortOpen(port) {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func formatInstallError(raw string) string {
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "your xcode") && strings.Contains(lower, "outdated"):
		return "Your Xcode app is outdated. Update it from the App Store, then try again."
	case strings.Contains(lower, "xcode") && strings.Contains(lower, "outdated"):
		return "Your Command Line Tools are outdated. Open Terminal and run:\nsudo xcode-select --install"
	case strings.Contains(lower, "xcode license") || strings.Contains(lower, "xcodebuild -license"):
		return "You need to accept the Xcode license. Open Terminal and run:\nsudo xcodebuild -license accept"
	case strings.Contains(lower, "no developer tools") || strings.Contains(lower, "command line tools"):
		return "Xcode Command Line Tools are required. Open Terminal and run:\nxcode-select --install"
	case strings.Contains(lower, "untrusted tap"):
		return "A Homebrew tap is not trusted. Open Terminal and run:\nbrew trust mongodb/brew"
	case strings.Contains(lower, "brew: command not found") || strings.Contains(lower, "brew not found"):
		return "Homebrew is not installed. Visit https://brew.sh to install it."
	case strings.Contains(lower, "already installed"):
		return "This service is already installed. Try restarting Soca Manager."
	case strings.Contains(lower, "network") || strings.Contains(lower, "could not resolve"):
		return "Network error — check your internet connection and try again."
	}
	if len(raw) > 300 {
		lines := strings.Split(raw, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			l := strings.TrimSpace(lines[i])
			if strings.HasPrefix(strings.ToLower(l), "error:") {
				return l
			}
		}
		return lines[len(lines)-1]
	}
	return raw
}

func (a *App) emitError(msg string) {
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "app:error", msg)
	}
}

func (a *App) emitEvent(event string, data interface{}) {
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, event, data)
	}
}

// findFreePort returns the first port from start on that nothing listens on
// and that can be bound locally, or 0 after 100 tries.
func findFreePort(start int) int {
	for p := start; p < start+100 && p <= 65535; p++ {
		if isPortOpen(p) {
			continue
		}
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			continue
		}
		l.Close()
		return p
	}
	return 0
}

// isSocAdminOn reports whether a socAdmin server answers on port, through its
// /-/health route.
func isSocAdminOn(port int) bool {
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/-/health", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return resp.StatusCode == http.StatusOK && strings.Contains(string(body), `"status":"ok"`)
}

func isPortOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func (a *App) configPath() string {
	return filepath.Join(a.configDir, "manager.conf")
}

func (a *App) loadConfig() {
	data, err := os.ReadFile(a.configPath())
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key, val := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		switch key {
		case "port":
			if p, _ := strconv.Atoi(val); p >= 1024 && p <= 65535 {
				a.port = p
			}
		case "autoStart":
			a.autoStart = val == "true"
		case "openOnStart":
			a.openOnStart = val == "true"
		case "mysqlPort":
			if p, _ := strconv.Atoi(val); p >= 1024 && p <= 65535 {
				a.mysqlPort = p
			}
		case "pgPort":
			if p, _ := strconv.Atoi(val); p >= 1024 && p <= 65535 {
				a.pgPort = p
			}
		case "mongoPort":
			if p, _ := strconv.Atoi(val); p >= 1024 && p <= 65535 {
				a.mongoPort = p
			}
		case "projectDir":
			if val != "" {
				a.projectDir = val
			}
		}
	}
}

func (a *App) saveConfig() {
	content := fmt.Sprintf(
		"port=%d\nautoStart=%t\nopenOnStart=%t\nmysqlPort=%d\npgPort=%d\nmongoPort=%d\nprojectDir=%s\n",
		a.port, a.autoStart, a.openOnStart, a.mysqlPort, a.pgPort, a.mongoPort, a.projectDir,
	)
	os.WriteFile(a.configPath(), []byte(content), 0600)
	os.Chmod(a.configPath(), 0600)
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm %ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// restrictConfigDir creates ~/.socadmin for its owner only: it holds the
// socAdmin accounts, saved connections and logs. Folders created by older
// versions were readable by every account on the machine, so the mode is
// fixed on existing ones too.
func restrictConfigDir(dir string) {
	os.MkdirAll(dir, 0700)
	os.Chmod(dir, 0700)
}

// ─── socAdmin accounts (behind the computer password) ──────────

// accountsUnlockTTL is how long the accounts stay visible after the
// computer password: long enough to look one up and reset it.
const accountsUnlockTTL = 5 * time.Minute

type Account struct {
	Email     string `json:"email"`
	Role      string `json:"role"`
	CreatedAt string `json:"created_at"`
}

// UnlockAccounts asks the computer password (or Touch ID / Windows Hello)
// through the system dialog. The accounts and their reset stay locked
// otherwise, whatever the window does.
func (a *App) UnlockAccounts() error {
	if err := verifyUserOS("Soca Manager needs your computer password to manage the socAdmin accounts."); err != nil {
		log.Printf("[accounts] unlock refused: %v", err)
		return err
	}
	a.accountsMu.Lock()
	a.accountsUnlockedUntil = time.Now().Add(accountsUnlockTTL)
	a.accountsMu.Unlock()
	log.Printf("[accounts] unlocked")
	return nil
}

func (a *App) LockAccounts() {
	a.accountsMu.Lock()
	a.accountsUnlockedUntil = time.Time{}
	a.accountsMu.Unlock()
}

func (a *App) checkAccountsUnlocked() error {
	a.accountsMu.Lock()
	defer a.accountsMu.Unlock()
	if time.Now().After(a.accountsUnlockedUntil) {
		return fmt.Errorf("locked: confirm your computer password first")
	}
	return nil
}

func (a *App) ListAccounts() ([]Account, error) {
	if err := a.checkAccountsUnlocked(); err != nil {
		return nil, err
	}
	out, err := a.runSocAdminCLI("", "--list-users", "--json")
	if err != nil {
		return nil, err
	}
	var accounts []Account
	if err := json.Unmarshal(out, &accounts); err != nil {
		return nil, fmt.Errorf("unexpected answer from socadmin: %v", err)
	}
	return accounts, nil
}

func (a *App) ResetAccountPassword(email, password string) error {
	if err := a.checkAccountsUnlocked(); err != nil {
		return err
	}
	if strings.ContainsAny(password, "\n\r\x00") {
		return fmt.Errorf("the password cannot contain line breaks")
	}
	if _, err := a.runSocAdminCLI(password, "--reset-password", email, "--password-stdin"); err != nil {
		log.Printf("[accounts] password reset for %s failed: %v", email, err)
		return err
	}
	log.Printf("[accounts] password reset for %s", email)
	return nil
}

// runSocAdminCLI runs the socadmin binary on the Manager's data folder and
// returns its stdout. input, when set, goes to stdin (passwords never go in
// argv, where any user sees them with ps).
func (a *App) runSocAdminCLI(input string, args ...string) ([]byte, error) {
	binPath := a.findBinary()
	if binPath == "" {
		return nil, fmt.Errorf("socAdmin binary not found")
	}
	cmd := exec.Command(binPath, args...)
	if a.projectDir != "" {
		cmd.Dir = a.projectDir
	} else {
		cmd.Dir = a.configDir
	}
	cmd.Env = append(os.Environ(), fmt.Sprintf("DATA_DIR=%s", a.configDir))
	if input != "" {
		cmd.Stdin = strings.NewReader(input + "\n")
	}
	configureCmdOS(cmd)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(stderr.String()), "Error: "))
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return out, nil
}
