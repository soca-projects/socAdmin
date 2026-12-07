// @soleil-clems: Auth - AES-256 key storage outside the database (env var or OS keyring)
package auth

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/zalando/go-keyring"
)

// The AES-256 key that encrypts saved DB passwords must not sit next to
// them: whoever copied socadmin.db would get both. It comes from, in order:
//  1. ENCRYPTION_KEY (64 hex chars), for Docker and servers;
//  2. the OS keyring (GNOME Keyring / KWallet, macOS Keychain, Windows
//     Credential Manager), for the Manager on a desktop;
//  3. the database, as before, only when neither exists (a server without a
//     keyring), with a warning.
// A key found in the database is moved to the first two and then deleted
// from it, so existing saved connections stay readable.

const keyringService = "socAdmin"

// keyringTimeout bounds a keyring call: a locked keyring waits for the user
// to unlock it, and a server without one must not hang at startup.
const keyringTimeout = 30 * time.Second

func keyringAccount(dbPath string) string {
	if abs, err := filepath.Abs(dbPath); err == nil {
		dbPath = abs
	}
	// One key per database: several data folders can live on one machine.
	return "encryption-key:" + dbPath
}

// LoadEncryptionKey returns the AES-256 key for dbPath and where it is kept.
func (r *Repository) LoadEncryptionKey(dbPath string) ([]byte, string, error) {
	dbKey, err := r.storedEncryptionKey()
	if err != nil {
		return nil, "", err
	}

	if env := os.Getenv("ENCRYPTION_KEY"); env != "" {
		key, err := hex.DecodeString(env)
		if err != nil || len(key) != 32 {
			return nil, "", fmt.Errorf("ENCRYPTION_KEY must be 64 hexadecimal characters (generate one with: openssl rand -hex 32)")
		}
		if dbKey != nil && !bytes.Equal(dbKey, key) {
			return nil, "", fmt.Errorf("ENCRYPTION_KEY differs from the key that encrypted this database's saved connections.\n" +
				"  Unset ENCRYPTION_KEY to keep using the existing key, or delete the saved connections first")
		}
		if err := r.deleteStoredEncryptionKey(); err != nil {
			return nil, "", err
		}
		return key, "ENCRYPTION_KEY", nil
	}

	account := keyringAccount(dbPath)
	stored, err := withTimeout(func() (string, error) { return keyring.Get(keyringService, account) })
	switch {
	case err == nil:
		key, decErr := hex.DecodeString(stored)
		if decErr != nil || len(key) != 32 {
			return nil, "", fmt.Errorf("the encryption key in the system keyring is corrupted (entry %q)", account)
		}
		if dbKey != nil && !bytes.Equal(dbKey, key) {
			// The database (restored from a backup, say) was encrypted with
			// its own key: that one decrypts its data, so it wins.
			key = dbKey
			if _, err := withTimeout(func() (string, error) { return "", keyring.Set(keyringService, account, hex.EncodeToString(key)) }); err != nil {
				return key, "database", nil
			}
		}
		if err := r.deleteStoredEncryptionKey(); err != nil {
			return nil, "", err
		}
		return key, "system keyring", nil

	case errors.Is(err, keyring.ErrNotFound):
		key := dbKey
		if key == nil {
			if key, err = newEncryptionKey(); err != nil {
				return nil, "", err
			}
		}
		if _, err := withTimeout(func() (string, error) { return "", keyring.Set(keyringService, account, hex.EncodeToString(key)) }); err != nil {
			log.Printf("Warning: cannot write to the system keyring (%v)", err)
			return r.keyInDatabase(key, dbKey)
		}
		// Only delete the database copy once the keyring really holds it.
		check, err := withTimeout(func() (string, error) { return keyring.Get(keyringService, account) })
		if err != nil || check != hex.EncodeToString(key) {
			log.Printf("Warning: the system keyring did not keep the encryption key")
			return r.keyInDatabase(key, dbKey)
		}
		if err := r.deleteStoredEncryptionKey(); err != nil {
			return nil, "", err
		}
		return key, "system keyring", nil

	default:
		// No keyring (a server, a container): keep the previous behaviour.
		log.Printf("Warning: no system keyring (%v). The encryption key stays in socadmin.db: "+
			"set ENCRYPTION_KEY to keep it out of the database", err)
		key := dbKey
		if key == nil {
			if key, err = newEncryptionKey(); err != nil {
				return nil, "", err
			}
		}
		return r.keyInDatabase(key, dbKey)
	}
}

func (r *Repository) keyInDatabase(key, dbKey []byte) ([]byte, string, error) {
	if dbKey == nil {
		if _, err := r.db.Exec("INSERT INTO settings (key, value) VALUES ('encryption_key', ?)", hex.EncodeToString(key)); err != nil {
			return nil, "", fmt.Errorf("failed to save encryption key: %w", err)
		}
	}
	return key, "database", nil
}

// storedEncryptionKey returns the key kept in the database, or nil.
func (r *Repository) storedEncryptionKey() ([]byte, error) {
	var secret string
	err := r.db.QueryRow("SELECT value FROM settings WHERE key = 'encryption_key'").Scan(&secret)
	if err != nil {
		return nil, nil
	}
	key, err := hex.DecodeString(secret)
	if err != nil {
		return nil, fmt.Errorf("the encryption key in the database is corrupted: %w", err)
	}
	return key, nil
}

func (r *Repository) deleteStoredEncryptionKey() error {
	res, err := r.db.Exec("DELETE FROM settings WHERE key = 'encryption_key'")
	if err != nil {
		return fmt.Errorf("failed to remove the encryption key from the database: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	// The deleted row stays on disk in free pages: VACUUM rewrites the
	// database without them, then the checkpoint copies that into the file
	// and empties the WAL, so the key is not readable on disk any more.
	r.db.Exec("VACUUM")
	r.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return nil
}

func newEncryptionKey() ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("failed to generate encryption key: %w", err)
	}
	return key, nil
}

func withTimeout(f func() (string, error)) (string, error) {
	type result struct {
		v   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := f()
		ch <- result{v, err}
	}()
	select {
	case res := <-ch:
		return res.v, res.err
	case <-time.After(keyringTimeout):
		return "", fmt.Errorf("the system keyring did not answer")
	}
}
