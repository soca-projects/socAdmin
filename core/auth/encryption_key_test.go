// @soleil-clems: Auth - Encryption key storage tests
package auth

import (
	"bytes"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"
)

func newKeyTestRepo(t *testing.T) (*Repository, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "socadmin.db")
	r, err := NewRepository(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.db.Close() })
	return r, dbPath
}

func TestEncryptionKeyMovesFromDatabaseToKeyring(t *testing.T) {
	keyring.MockInit()
	t.Setenv("ENCRYPTION_KEY", "")
	r, dbPath := newKeyTestRepo(t)

	// An install from before this change: the key sits in the database.
	old := bytes.Repeat([]byte{7}, 32)
	if _, err := r.db.Exec("INSERT INTO settings (key, value) VALUES ('encryption_key', ?)", hex.EncodeToString(old)); err != nil {
		t.Fatal(err)
	}

	key, source, err := r.LoadEncryptionKey(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, old) || source != "system keyring" {
		t.Fatalf("got source %q, same key %v: the old key must move to the keyring", source, bytes.Equal(key, old))
	}
	if k, _ := r.storedEncryptionKey(); k != nil {
		t.Fatal("the key is still in the database")
	}

	// Next start: same key, from the keyring.
	again, _, err := r.LoadEncryptionKey(dbPath)
	if err != nil || !bytes.Equal(again, old) {
		t.Fatalf("second load: %v, same key %v", err, bytes.Equal(again, old))
	}
}

func TestEncryptionKeyNewInstallUsesKeyring(t *testing.T) {
	keyring.MockInit()
	t.Setenv("ENCRYPTION_KEY", "")
	r, dbPath := newKeyTestRepo(t)

	key, source, err := r.LoadEncryptionKey(dbPath)
	if err != nil || len(key) != 32 || source != "system keyring" {
		t.Fatalf("key len %d, source %q, err %v", len(key), source, err)
	}
	if k, _ := r.storedEncryptionKey(); k != nil {
		t.Fatal("a new key must not be written to the database")
	}
}

func TestEncryptionKeyFromEnv(t *testing.T) {
	keyring.MockInit()
	env := bytes.Repeat([]byte{9}, 32)
	t.Setenv("ENCRYPTION_KEY", hex.EncodeToString(env))
	r, dbPath := newKeyTestRepo(t)

	key, source, err := r.LoadEncryptionKey(dbPath)
	if err != nil || !bytes.Equal(key, env) || source != "ENCRYPTION_KEY" {
		t.Fatalf("source %q, err %v", source, err)
	}
}

func TestEncryptionKeyEnvMustMatchExistingData(t *testing.T) {
	keyring.MockInit()
	r, dbPath := newKeyTestRepo(t)
	r.db.Exec("INSERT INTO settings (key, value) VALUES ('encryption_key', ?)", hex.EncodeToString(bytes.Repeat([]byte{1}, 32)))

	t.Setenv("ENCRYPTION_KEY", hex.EncodeToString(bytes.Repeat([]byte{2}, 32)))
	if _, _, err := r.LoadEncryptionKey(dbPath); err == nil {
		t.Fatal("a different ENCRYPTION_KEY would make saved connections unreadable: it must be refused")
	}
	if k, _ := r.storedEncryptionKey(); k == nil {
		t.Fatal("the existing key must stay when ENCRYPTION_KEY is refused")
	}
}

func TestEncryptionKeyInvalidEnv(t *testing.T) {
	keyring.MockInit()
	t.Setenv("ENCRYPTION_KEY", "too-short")
	r, dbPath := newKeyTestRepo(t)
	if _, _, err := r.LoadEncryptionKey(dbPath); err == nil {
		t.Fatal("an invalid ENCRYPTION_KEY must be refused")
	}
}
