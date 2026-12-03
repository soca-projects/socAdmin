// @soleil-clems: Manager - Linux platform (apt/dnf, systemctl)
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func init() {
	restoreVSCodeSnapEnv()

	// WebKitGTK's DMA-BUF renderer leaves the window blank or white on many
	// setups (virtual machines, NVIDIA, some Wayland sessions). Turn it off
	// unless the user chose otherwise. Must run before WebKit is loaded.
	if os.Getenv("WEBKIT_DISABLE_DMABUF_RENDERER") == "" {
		os.Setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1")
	}
}

// restoreVSCodeSnapEnv undoes what the VS Code snap injects into its terminal
// (GSETTINGS_SCHEMA_DIR, GTK_PATH, GIO_MODULE_DIR... pointing into the snap).
// GTK started with those reads the snap's outdated GNOME schemas and aborts in
// gtk_init, so `make start` from a VS Code terminal crashed. The snap keeps
// each original value in <NAME>_VSCODE_SNAP_ORIG (empty = it was unset).
func restoreVSCodeSnapEnv() {
	const suffix = "_VSCODE_SNAP_ORIG"
	for _, kv := range os.Environ() {
		key, orig, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasSuffix(key, suffix) {
			continue
		}
		name := strings.TrimSuffix(key, suffix)
		if orig == "" {
			os.Unsetenv(name)
		} else {
			os.Setenv(name, orig)
		}
		os.Unsetenv(key)
	}
}

func configureCmdOS(_ *exec.Cmd) {}

// postInstallOS gives MySQL and PostgreSQL an account socAdmin can log in
// with: their admin accounts (root, postgres) refuse passwords on Linux.
func postInstallOS(a *App, name string) string {
	if name != "MySQL" && name != "PostgreSQL" {
		return ""
	}
	password := randomPassword()
	if err := resetDBPasswordOS(a, name, dbAccountUser, password); err != nil {
		log.Printf("[install] %s: could not create the %s account: %v", name, dbAccountUser, err)
		return fmt.Sprintf("%s installed, but its login could not be created: use \"Reset password\" on %s.", name, name)
	}
	return dbAccountInfo(name, password)
}

// resetDBPasswordOS creates the account or sets its password through the
// helper, which reaches the server as root over its local socket: it works
// with the old password forgotten.
func resetDBPasswordOS(a *App, name, user, password string) error {
	switch name {
	case "MySQL":
		return runHelperInput(password, "set-db-password-mysql", user)
	case "PostgreSQL":
		return runHelperInput(password, "set-db-password-postgresql", user, strconv.Itoa(a.pgPort))
	default:
		return fmt.Errorf("%s has no password to reset", name)
	}
}

func canResetDBPasswordOS() bool { return true }

var extraSearchPaths = linuxSearchPaths()

func linuxSearchPaths() []string {
	paths := []string{"/usr/bin", "/usr/sbin"}
	paths = append(paths, postgresVersionDirs("/usr/lib/postgresql/*/bin")...)
	return append(paths, "/usr/lib/mysql/bin", "/usr/local/bin", "/snap/bin")
}

// postgresVersionDirs expands a pattern whose * is a PostgreSQL major
// version (Debian/Ubuntu keep one folder per version) and returns the
// matches newest first, so any version works, not only a hardcoded list.
func postgresVersionDirs(pattern string) []string {
	dirs, _ := filepath.Glob(pattern)
	version := func(p string) int {
		parts := strings.Split(p, "/")
		for i, part := range parts {
			if part == "postgresql" && i+1 < len(parts) {
				v, _ := strconv.Atoi(parts[i+1])
				return v
			}
		}
		return 0
	}
	sort.Slice(dirs, func(i, j int) bool { return version(dirs[i]) > version(dirs[j]) })
	return dirs
}

func binaryName() string { return "socadmin" }

func findPackageManager() string { return linuxPackageManager() }

func findPIDOnPortOS(port int) int {
	out, err := exec.Command("ss", "-tlnp", fmt.Sprintf("sport = :%d", port)).CombinedOutput()
	if err == nil {
		re := regexp.MustCompile(`pid=(\d+)`)
		if m := re.FindStringSubmatch(string(out)); len(m) > 1 {
			pid, _ := strconv.Atoi(m[1])
			return pid
		}
	}
	// fuser prints "8080/tcp:" on stderr and the PIDs on stdout: read stdout only.
	out, err = exec.Command("fuser", fmt.Sprintf("%d/tcp", port)).Output()
	if err == nil {
		if fields := strings.Fields(string(out)); len(fields) > 0 {
			pid, _ := strconv.Atoi(fields[0])
			return pid
		}
	}
	return 0
}

func detectSourceOS(binPath string) string {
	if _, err := exec.LookPath("dpkg"); err == nil {
		out, err := exec.Command("dpkg", "-S", binPath).CombinedOutput()
		if err == nil && !strings.Contains(string(out), "not found") {
			return "apt"
		}
	}
	if _, err := exec.LookPath("rpm"); err == nil {
		out, err := exec.Command("rpm", "-qf", binPath).CombinedOutput()
		if err == nil && !strings.Contains(string(out), "not owned") {
			return "dnf"
		}
	}
	if strings.Contains(binPath, "/snap/") {
		return "snap"
	}
	return "system"
}

func canInstallServicesOS() bool {
	if _, err := exec.LookPath("apt-get"); err == nil {
		return true
	}
	if _, err := exec.LookPath("dnf"); err == nil {
		return true
	}
	return false
}

func linuxPackageManager() string {
	if _, err := exec.LookPath("apt-get"); err == nil {
		return "apt"
	}
	if _, err := exec.LookPath("dnf"); err == nil {
		return "dnf"
	}
	return ""
}

// ─── Privileged command execution ───────────────────────────────

const helperPath = "/usr/lib/soca-manager/soca-helper"

func findFullPath(name string) string {
	for _, dir := range []string{"/usr/bin", "/usr/sbin", "/usr/local/bin", "/bin", "/sbin"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return name
}

// devHelperPath finds build/linux/soca-helper in the source tree, for a
// Manager run from the repo (make start) where the package is not installed.
func devHelperPath() string {
	execPath, _ := os.Executable()
	roots := []string{
		detectProjectDir(),
		filepath.Join(filepath.Dir(execPath), "..", "..", ".."), // manager/build/bin → repo root
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		p := filepath.Join(root, "build", "linux", "soca-helper")
		if _, err := os.Stat(p); err == nil {
			abs, _ := filepath.Abs(p)
			return abs
		}
	}
	return ""
}

func runHelper(command string, args ...string) error {
	return runHelperInput("", command, args...)
}

// runHelperInput runs the helper with input on its stdin: secrets go there,
// never in argv where any user can read them with ps.
func runHelperInput(input string, command string, args ...string) error {
	helperCmd := func(name string, argv ...string) *exec.Cmd {
		c := exec.Command(name, argv...)
		if input != "" {
			c.Stdin = strings.NewReader(input + "\n")
		}
		return c
	}
	if _, err := os.Stat(helperPath); err != nil {
		// Dev mode: no sudoers rule covers the repo copy, so pkexec asks for
		// the admin password. bash runs it since git keeps it non-executable.
		dev := devHelperPath()
		if dev == "" {
			return fmt.Errorf("soca-helper not found at %s — reinstall the package", helperPath)
		}
		log.Printf("[helper] package helper missing, using %s", dev)
		out, err := helperCmd(findFullPath("pkexec"), append([]string{"/bin/bash", dev, command}, args...)...).CombinedOutput()
		if err != nil {
			log.Printf("[helper] %s %v failed: %s", command, args, strings.TrimSpace(string(out)))
			return fmt.Errorf("soca-helper %s failed: %s", command, strings.TrimSpace(string(out)))
		}
		log.Printf("[helper] %s %v ok: %s", command, args, lastLines(string(out), 5))
		return nil
	}

	sudoBin := findFullPath("sudo")
	out, err := helperCmd(sudoBin, append([]string{"-n", helperPath, command}, args...)...).CombinedOutput()
	if err == nil {
		log.Printf("[helper] %s %v ok: %s", command, args, lastLines(string(out), 5))
		return nil
	}
	log.Printf("[helper] sudo -n failed: %s", strings.TrimSpace(string(out)))

	pkexecBin := findFullPath("pkexec")
	out, err = helperCmd(pkexecBin, append([]string{helperPath, command}, args...)...).CombinedOutput()
	if err != nil {
		log.Printf("[helper] %s %v failed: %s", command, args, strings.TrimSpace(string(out)))
		// pkexec: 126 = password dialog dismissed, 127 = not authorized.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && (exitErr.ExitCode() == 126 || exitErr.ExitCode() == 127) {
			return fmt.Errorf("only an administrator of this computer can do this")
		}
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	log.Printf("[helper] %s %v ok (pkexec): %s", command, args, lastLines(string(out), 5))
	return nil
}

// lastLines keeps the end of a command's output for the log: apt prints
// hundreds of progress lines, the outcome is at the bottom.
func lastLines(out string, n int) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// ─── Install / Uninstall ────────────────────────────────────────

func installServiceOS(a *App, name string) error {
	a.emitEvent("install:progress", fmt.Sprintf("Installing %s...", name))

	// The server is not installed yet, so anything answering on its port is
	// another program (often a Docker container): install on a free port
	// instead of letting the package start, crash on "address in use", loop.
	port := a.servicePort(name)
	target := port
	if isPortOpen(port) {
		target = findFreePort(port + 1)
		if target == 0 {
			return fmt.Errorf("port %d is used by another program and no free port was found after it", port)
		}
		a.emitEvent("install:progress", fmt.Sprintf("Port %d is already used by another program: %s will use port %d", port, name, target))
	}
	portArg := strconv.Itoa(target)

	switch name {
	case "MySQL":
		if target != port {
			// Before installing, so the package's own first start uses it.
			if err := runHelper("set-port-mysql", portArg); err != nil {
				return err
			}
		}
		if err := runHelper("install-mysql"); err != nil {
			return err
		}
	case "PostgreSQL":
		if err := runHelper("install-postgresql"); err != nil {
			return err
		}
		// Debian/Ubuntu create the cluster on a port of their own choosing.
		if clusterPort := debianPostgresPort(); clusterPort > 0 && clusterPort != port {
			target = clusterPort
		} else if target != port {
			if err := runHelper("set-port-postgresql", portArg); err != nil {
				return err
			}
			runHelper("start-postgresql")
		}
	case "MongoDB":
		if err := runHelper("install-mongodb"); err != nil {
			return err
		}
		if target != port {
			if err := runHelper("set-port-mongodb", portArg); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown service: %s", name)
	}

	if target != port {
		a.setServicePort(name, target)
		a.emitEvent("install:info", fmt.Sprintf("Port %d was already used by another program, so %s was installed on port %d.", port, name, target))
	}
	return nil
}

// debianPostgresPort reads the port of the newest "main" cluster from
// pg_lsclusters (Debian/Ubuntu), or 0 when it is not available.
func debianPostgresPort() int {
	out, err := exec.Command("pg_lsclusters", "-h").Output()
	if err != nil {
		return 0
	}
	bestVer, bestPort := -1, 0
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != "main" {
			continue
		}
		ver, _ := strconv.Atoi(f[0])
		p, err := strconv.Atoi(f[2])
		if err == nil && ver > bestVer {
			bestVer, bestPort = ver, p
		}
	}
	return bestPort
}

func uninstallServiceOS(a *App, name string) error {
	a.emitEvent("uninstall:progress", fmt.Sprintf("Uninstalling %s...", name))

	switch name {
	case "MySQL":
		return runHelper("remove-mysql")
	case "PostgreSQL":
		return runHelper("remove-postgresql")
	case "MongoDB":
		return runHelper("remove-mongodb")
	default:
		return fmt.Errorf("unknown service: %s", name)
	}
}

// ─── Start / Stop ────────────────────────────────────────────────

func startServiceOS(a *App, name string) error {
	switch name {
	case "MySQL":
		return a.startMySQLLinux()
	case "PostgreSQL":
		return a.startPostgresLinux()
	case "MongoDB":
		return a.startMongoLinux()
	}
	return fmt.Errorf("unknown service: %s", name)
}

func stopServiceOS(a *App, name string) error {
	switch name {
	case "MySQL":
		return a.stopMySQLLinux()
	case "PostgreSQL":
		return a.stopPostgresLinux()
	case "MongoDB":
		return a.stopMongoLinux()
	}
	return fmt.Errorf("unknown service: %s", name)
}

// ─── MySQL ───────────────────────────────────────────────────────

func (a *App) startMySQLLinux() error {
	if err := runHelper("start-mysql"); err == nil {
		return nil
	}
	if path := findBin("mysqld_safe"); path != "" {
		cmd := exec.Command(path, fmt.Sprintf("--port=%d", a.mysqlPort))
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("mysqld_safe failed: %v", err)
		}
		go cmd.Wait()
		return nil
	}
	return fmt.Errorf("MySQL not found")
}

func (a *App) stopMySQLLinux() error {
	if a.stopViaHelper("MySQL", "stop-mysql") {
		return nil
	}
	if path := findBin("mysqladmin"); path != "" {
		exec.Command(path, "-u", "root", fmt.Sprintf("--port=%d", a.mysqlPort), "shutdown").CombinedOutput()
		if a.waitForPortClosedTimeout(a.mysqlPort, 5*time.Second) {
			return nil
		}
	}
	return a.killOnPort(a.mysqlPort, "MySQL")
}

// ─── PostgreSQL ──────────────────────────────────────────────────

func (a *App) startPostgresLinux() error {
	helperErr := runHelper("start-postgresql")
	if helperErr == nil {
		return nil
	}
	log.Printf("[service] start-postgresql via helper failed: %v", helperErr)
	if path := findBin("pg_ctl"); path != "" {
		dataDir := a.findPgDataDirLinux()
		if dataDir == "" {
			// System clusters (/var/lib/postgresql/N/main) are only readable by
			// the postgres user: the real cause is the helper, so report it.
			return helperErr
		}
		out, err := exec.Command(path, "start", "-D", dataDir, "-o", fmt.Sprintf("-p %d", a.pgPort), "-l", filepath.Join(a.configDir, "pg.log")).CombinedOutput()
		if err != nil {
			return fmt.Errorf("pg_ctl failed: %s", string(out))
		}
		return nil
	}
	return fmt.Errorf("PostgreSQL not found")
}

func (a *App) stopPostgresLinux() error {
	if a.stopViaHelper("PostgreSQL", "stop-postgresql") {
		return nil
	}
	if path := findBin("pg_ctl"); path != "" {
		dataDir := a.findPgDataDirLinux()
		if dataDir != "" {
			exec.Command(path, "stop", "-D", dataDir, "-m", "fast").CombinedOutput()
			if a.waitForPortClosedTimeout(a.pgPort, 5*time.Second) {
				return nil
			}
		}
	}
	return a.killOnPort(a.pgPort, "PostgreSQL")
}

func (a *App) findPgDataDirLinux() string {
	candidates := append(postgresVersionDirs("/var/lib/postgresql/*/main"), "/var/lib/pgsql/data")
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(c, "PG_VERSION")); err == nil {
			return c
		}
	}
	return ""
}

// ─── MongoDB ─────────────────────────────────────────────────────

func (a *App) startMongoLinux() error {
	if err := runHelper("start-mongod"); err == nil {
		return nil
	}
	if path := findBin("mongod"); path != "" {
		dbPath := filepath.Join(a.configDir, "mongo-data")
		os.MkdirAll(dbPath, 0755)
		logPath := filepath.Join(a.configDir, "mongod.log")
		out, err := exec.Command(path, "--port", fmt.Sprintf("%d", a.mongoPort), "--dbpath", dbPath, "--logpath", logPath, "--fork").CombinedOutput()
		if err != nil {
			return fmt.Errorf("mongod failed: %s", string(out))
		}
		return nil
	}
	return fmt.Errorf("MongoDB not found")
}

func (a *App) stopMongoLinux() error {
	if a.stopViaHelper("MongoDB", "stop-mongod") {
		return nil
	}
	if path := findBin("mongod"); path != "" {
		dbPath := filepath.Join(a.configDir, "mongo-data")
		exec.Command(path, "--shutdown", "--dbpath", dbPath).CombinedOutput()
		if a.waitForPortClosedTimeout(a.mongoPort, 5*time.Second) {
			return nil
		}
	}
	if path := findBin("mongosh"); path != "" {
		exec.Command(path, "--eval", "db.adminCommand({shutdown: 1})", "--quiet").CombinedOutput()
		if a.waitForPortClosedTimeout(a.mongoPort, 5*time.Second) {
			return nil
		}
	}
	return a.killOnPort(a.mongoPort, "MongoDB")
}

// ─── Helpers ────────────────────────────────────────────────────

func (a *App) waitForPortClosedTimeout(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !isPortOpen(port) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return !isPortOpen(port)
}

func (a *App) killOnPort(port int, name string) error {
	pid := findPIDOnPort(port)
	if pid > 0 {
		if proc, err := os.FindProcess(pid); err == nil {
			proc.Kill()
			log.Printf("[service] killed %s (pid %d) on port %d", name, pid, port)
		}
		return nil
	}
	if !isPortOpen(port) {
		return nil
	}
	return fmt.Errorf("could not stop %s", name)
}

// ownsServicePortOS reports whether the local server is what answers on port,
// rather than another program such as a Docker container publishing the same
// port. A port held by another user's process hides its PID from us, so the
// systemd unit state decides; a server we started ourselves is matched by name.
func ownsServicePortOS(name string, port int) bool {
	var units, procs []string
	switch name {
	case "MySQL":
		units, procs = []string{"mysql", "mysqld", "mariadb"}, []string{"mysqld", "mariadbd"}
	case "PostgreSQL":
		units, procs = []string{"postgresql@*"}, []string{"postgres"}
	case "MongoDB":
		units, procs = []string{"mongod"}, []string{"mongod"}
	default:
		return true
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return true // no systemd to ask: keep the old port-only behaviour
	}
	for _, u := range units {
		if exec.Command("systemctl", "is-active", "--quiet", u).Run() == nil {
			return true
		}
	}
	if pid := findPIDOnPortOS(port); pid > 0 {
		comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		for _, p := range procs {
			if strings.TrimSpace(string(comm)) == p {
				return true
			}
		}
	}
	return false
}

// stopViaHelper stops a systemd-managed server. Once the unit is down the
// stop succeeded, even if another program (Docker...) still holds the port.
func (a *App) stopViaHelper(name, command string) bool {
	if err := runHelper(command); err != nil {
		log.Printf("[service] %s via helper failed: %v", command, err)
		return false
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !isPortOpen(a.servicePort(name)) || !ownsServicePortOS(name, a.servicePort(name)) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

func repairMongoFCV(_ *App) error {
	return fmt.Errorf("automatic MongoDB repair is not yet supported on Linux")
}

// verifyUserPath is a no-op program whose polkit action (auth_self) makes
// pkexec ask the user's own password: proof that the person at the screen
// owns the session, not that they are an administrator.
const verifyUserPath = "/usr/lib/soca-manager/soca-verify-user"

func verifyUserOS(_ string) error {
	u, err := user.Current()
	if err != nil {
		return fmt.Errorf("cannot identify the current user: %v", err)
	}
	prog := verifyUserPath
	if _, err := os.Stat(prog); err != nil {
		// Dev mode, package not installed: polkit falls back to its generic
		// action, which asks an administrator password.
		prog = "/bin/true"
	}
	cmd := exec.Command(findFullPath("pkexec"), "--user", u.Username, prog)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && (exitErr.ExitCode() == 126 || exitErr.ExitCode() == 127) {
		return fmt.Errorf("authentication cancelled or refused")
	}
	return fmt.Errorf("authentication failed: %s", strings.TrimSpace(string(out)))
}
