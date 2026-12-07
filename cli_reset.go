package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"strings"
	"text/tabwriter"

	"github.com/soleilouisol/socAdmin/core/auth"
	"github.com/soleilouisol/socAdmin/core/logger"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"
)

// runPasswordReset is the CLI password-reset flow.
// Locks down via filesystem perms — anyone who can run the binary AND read
// socadmin.db is already a de-facto admin. Asks for explicit confirmation
// to avoid scripted abuse, and writes an audit log line.
func runPasswordReset(repo *auth.Repository, email string) error {
	user, err := repo.FindByEmail(email)
	if err != nil {
		return fmt.Errorf("database error: %w", err)
	}
	if user == nil {
		return fmt.Errorf("You don't have any permissions for %q", email)
	}

	fmt.Printf("About to reset password for: %s (id=%d, role=%s)\n", user.Email, user.ID, user.Role)
	fmt.Printf("Type \"RESET %s\" to confirm: ", user.Email)
	reader := bufio.NewReader(os.Stdin)
	confirmation, _ := reader.ReadString('\n')
	confirmation = strings.TrimSpace(confirmation)
	expected := "RESET " + user.Email
	if confirmation != expected {
		return fmt.Errorf("confirmation mismatch, aborted")
	}

	fmt.Print("New password: ")
	pass1, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return fmt.Errorf("failed to read password: %w", err)
	}
	if err := auth.ValidatePassword(string(pass1)); err != nil {
		return err
	}

	fmt.Print("Confirm new password: ")
	pass2, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return fmt.Errorf("failed to read confirmation: %w", err)
	}
	if string(pass1) != string(pass2) {
		return fmt.Errorf("passwords do not match")
	}

	if err := setUserPassword(repo, user, pass1, "password_reset_cli"); err != nil {
		return err
	}
	fmt.Printf("Password updated for %s. All refresh tokens revoked.\n", user.Email)
	return nil
}

// runPasswordResetStdin resets a password without prompts: the new password
// is the first line of stdin, so it never appears in argv (visible in ps)
// nor in the shell history. Used by the Manager, which asks for the
// computer password first.
func runPasswordResetStdin(repo *auth.Repository, email string) error {
	user, err := repo.FindByEmail(email)
	if err != nil {
		return fmt.Errorf("database error: %w", err)
	}
	if user == nil {
		return fmt.Errorf("no account with the email %q", email)
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return fmt.Errorf("failed to read the password from stdin: %w", err)
	}
	password := strings.TrimRight(line, "\r\n")
	if err := auth.ValidatePassword(password); err != nil {
		return err
	}
	if err := setUserPassword(repo, user, []byte(password), "password_reset_stdin"); err != nil {
		return err
	}
	fmt.Printf("Password updated for %s. All refresh tokens revoked.\n", user.Email)
	return nil
}

func setUserPassword(repo *auth.Repository, user *auth.User, password []byte, event string) error {
	hashed, err := bcrypt.GenerateFromPassword(password, 12)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}
	if err := repo.UpdatePassword(user.ID, string(hashed)); err != nil {
		return fmt.Errorf("failed to update password: %w", err)
	}
	// Sessions opened with the old password end now.
	repo.RevokeAllRefreshTokens(user.ID)

	osUser := "unknown"
	if u, err := osUserName(); err == nil {
		osUser = u
	}
	logger.Auth(fmt.Sprintf("%s os_user=%s", event, osUser), user.ID, "cli")
	return nil
}

// runListUsers prints the accounts, for whoever forgot which email they
// signed up with. Same trust as -reset-password: reading socadmin.db already
// requires this machine's account (or the container's).
func runListUsers(repo *auth.Repository, asJSON bool) error {
	users, err := repo.ListUsers()
	if err != nil {
		return fmt.Errorf("database error: %w", err)
	}
	if asJSON {
		if users == nil {
			users = []auth.User{}
		}
		return json.NewEncoder(os.Stdout).Encode(users)
	}
	if len(users) == 0 {
		fmt.Println("No account yet: the first one is created from the socAdmin page.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "EMAIL\tROLE\tCREATED")
	for _, u := range users {
		fmt.Fprintf(w, "%s\t%s\t%s\n", u.Email, u.Role, u.CreatedAt.Format("2006-01-02"))
	}
	return w.Flush()
}

func osUserName() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}
