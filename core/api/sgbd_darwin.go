package api

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func sgbdSearchPaths() []string {
	paths := []string{
		// MAMP
		"/Applications/MAMP/Library/bin/mysql80/bin",
		"/Applications/MAMP/Library/bin/mysql57/bin",
		"/Applications/MAMP/Library/bin",
		// Homebrew (arm64)
		"/opt/homebrew/bin",
		"/opt/homebrew/opt/mysql/bin",
		"/opt/homebrew/opt/mongodb-community/bin",
		// Homebrew (Intel)
		"/usr/local/bin",
		"/usr/local/opt/mysql/bin",
		"/usr/local/opt/mongodb-community/bin",
	}
	paths = append(paths, homebrewPgBinDirs()...)
	return append(paths, "/opt/homebrew/opt/postgresql/bin", "/usr/local/opt/postgresql/bin")
}

// homebrewPgBinDirs lists /opt/homebrew/opt/postgresql@*/bin and
// /usr/local/opt/postgresql@*/bin, newest first, so any installed
// version is found without a hardcoded list.
func homebrewPgBinDirs() []string {
	var dirs []string
	for _, prefix := range []string{"/opt/homebrew/opt", "/usr/local/opt"} {
		matches, _ := filepath.Glob(prefix + "/postgresql@*/bin")
		dirs = append(dirs, matches...)
	}
	sort.Slice(dirs, func(i, j int) bool {
		return pgVersion(dirs[i]) > pgVersion(dirs[j])
	})
	return dirs
}

func pgVersion(path string) int {
	base := filepath.Base(filepath.Dir(path))
	if idx := strings.Index(base, "@"); idx >= 0 {
		v, _ := strconv.Atoi(base[idx+1:])
		return v
	}
	return 0
}
