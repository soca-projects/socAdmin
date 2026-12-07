// @soleil-clems: API - Installed database engines detection tests
package api

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDetectNothingInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	none := []string{t.TempDir()}

	t.Setenv("SOCADMIN_MANAGER", "")
	if got := detectInstalledSGBDIn(none); len(got) != 3 {
		t.Fatalf("Docker/server: got %v, want every engine (the databases are elsewhere)", got)
	}

	t.Setenv("SOCADMIN_MANAGER", "1")
	got := detectInstalledSGBDIn(none)
	if got == nil || len(got) != 0 {
		t.Fatalf("Soca Manager: got %#v, want an empty list so the page says no database is installed", got)
	}
}

func TestDetectServerNotClient(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("SOCADMIN_MANAGER", "1")
	dir := t.TempDir()
	for _, name := range []string{"psql", "mysql", "mongosh", "mongod"} {
		writeExecutable(t, dir, name)
	}
	if got := detectInstalledSGBDIn([]string{dir}); !reflect.DeepEqual(got, []string{"mongodb"}) {
		t.Fatalf("got %v, want only mongodb (clients alone are not installed engines)", got)
	}
}

func writeExecutable(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
}
