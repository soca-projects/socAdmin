// @soleil-clems: Auth - Sessions ended by a password change
package auth

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestPasswordChangeEndsOpenSessions(t *testing.T) {
	InitJWTSecret([]byte("test-secret-at-least-32-characters-long"))
	repo, err := NewRepository(filepath.Join(t.TempDir(), "socadmin.db"))
	if err != nil {
		t.Fatal(err)
	}
	user, err := repo.CreateUser("admin@example.com", "hash", "admin")
	if err != nil {
		t.Fatal(err)
	}
	SetSessionCheck(func(userID int64, issuedAt time.Time) bool {
		validAfter, err := repo.SessionsValidAfter(userID)
		return err == nil && issuedAt.Unix() >= validAfter
	})
	t.Cleanup(func() { SetSessionCheck(nil) })

	handler := AuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	call := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}

	before, err := GenerateAccessToken(user)
	if err != nil {
		t.Fatal(err)
	}
	if code := call(before); code != http.StatusOK {
		t.Fatalf("open session: got %d, want 200", code)
	}

	// Token iat has a one-second resolution: change the password a second later.
	time.Sleep(1100 * time.Millisecond)
	if err := repo.UpdatePassword(user.ID, "new-hash"); err != nil {
		t.Fatal(err)
	}
	if code := call(before); code != http.StatusUnauthorized {
		t.Fatalf("session opened before the password change: got %d, want 401", code)
	}

	after, _ := GenerateAccessToken(user)
	if code := call(after); code != http.StatusOK {
		t.Fatalf("session opened after the password change: got %d, want 200", code)
	}
}
