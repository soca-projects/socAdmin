package api

import (
	"path/filepath"
	"sort"
	"strconv"
)

func sgbdSearchPaths() []string {
	paths := []string{
		"/usr/bin",
		"/usr/sbin",
	}
	paths = append(paths, postgresBinDirs()...)
	return append(paths,
		"/usr/lib/mysql/bin",
		"/usr/local/bin",
		"/snap/bin",
	)
}

// postgresBinDirs lists /usr/lib/postgresql/<major>/bin, newest first.
// Debian/Ubuntu install the server binaries there, one folder per major
// version, so the list cannot be hardcoded (Ubuntu 26.04 ships 18).
func postgresBinDirs() []string {
	dirs, _ := filepath.Glob("/usr/lib/postgresql/*/bin")
	sort.Slice(dirs, func(i, j int) bool {
		vi, _ := strconv.Atoi(filepath.Base(filepath.Dir(dirs[i])))
		vj, _ := strconv.Atoi(filepath.Base(filepath.Dir(dirs[j])))
		return vi > vj
	})
	return dirs
}
