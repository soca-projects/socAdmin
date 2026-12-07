// @soleil-clems: Manager - macOS platform tests
package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestOwnsServicePortOS_DockerMySQL(t *testing.T) {
	out, _ := exec.Command("docker", "ps", "--filter", "name=t-mysql", "--format", "{{.Status}}").CombinedOutput()
	if !strings.Contains(string(out), "Up") {
		t.Skip("Docker container t-mysql is not running (start it with: docker run -d --name t-mysql -p 3306:3306 -e MYSQL_ROOT_PASSWORD=x mysql:8)")
	}
	if ownsServicePortOS("MySQL", 3306) {
		t.Error("ownsServicePortOS should return false when a Docker container holds the port")
	}
}

func TestResetMySQLViaInitFile_BadDataDir(t *testing.T) {
	out, _ := exec.Command("brew", "services", "list").CombinedOutput()
	if !strings.Contains(string(out), "mysql") {
		t.Skip("MySQL is not installed via Homebrew")
	}
	exec.Command("brew", "services", "start", "mysql").CombinedOutput()
	defer exec.Command("brew", "services", "start", "mysql").CombinedOutput()

	a := &App{mysqlPort: 3306}
	origDataDir := findMySQLDataDirDarwin
	findMySQLDataDirDarwin = func() string { return "/tmp/fake-socadmin-datadir-does-not-exist" }
	defer func() { findMySQLDataDirDarwin = origDataDir }()

	err := resetMySQLViaInitFile(a, "socadmin", "testpw")
	if err == nil {
		t.Error("expected error with invalid datadir")
	}

	// MySQL must be running again after the failed reset
	if !isPortOpen(3306) {
		t.Error("MySQL should have been restarted after the failed init-file attempt")
	}

	// Temp dir must be cleaned up
	entries, _ := os.ReadDir(os.TempDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "socadmin-mysql-") {
			t.Errorf("temp dir not cleaned up: %s", e.Name())
		}
	}
}
