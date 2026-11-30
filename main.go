// @soleil-clems: Main - Server entrypoint & bootstrap
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/soleilouisol/socAdmin/core/api"
	"github.com/soleilouisol/socAdmin/core/auth"
	"github.com/soleilouisol/socAdmin/core/security"
	"github.com/soleilouisol/socAdmin/core/service"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	resetEmail := flag.String("reset-password", "", "Reset the password of the user with this email (interactive). Does not start the server.")
	passwordStdin := flag.Bool("password-stdin", false, "With -reset-password: read the new password from stdin, without prompts (for scripts and the Manager).")
	listUsers := flag.Bool("list-users", false, "List the socAdmin accounts (email, role, creation date). Does not start the server.")
	jsonOut := flag.Bool("json", false, "With -list-users: print JSON.")
	flag.Parse()

	// Data directory: all persistent files (socadmin.db, TLS certs, etc.)
	// live here. Configurable via DATA_DIR env var, defaults to current dir.
	dataDir := os.Getenv("DATA_DIR")
	if dataDir != "" {
		if err := os.MkdirAll(dataDir, 0700); err != nil {
			log.Fatalf("Failed to create data directory %s: %v", dataDir, err)
		}
		// MkdirAll keeps the mode of an existing folder: older versions left
		// it readable by every account on the machine.
		os.Chmod(dataDir, 0700)
	}
	dbPath := "socadmin.db"
	if dataDir != "" {
		dbPath = dataDir + "/socadmin.db"
	}

	restrictDBFiles(dbPath)
	authRepo, err := auth.NewRepository(dbPath)
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	restrictDBFiles(dbPath)

	if *listUsers {
		if err := runListUsers(authRepo, *jsonOut); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	if *resetEmail != "" && *passwordStdin {
		if err := runPasswordResetStdin(authRepo, *resetEmail); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	if *resetEmail != "" {
		if err := runPasswordReset(authRepo, *resetEmail); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Initialize JWT secret: prefer JWT_SECRET env var (recommended in prod),
	// fallback to auto-generated secret in SQLite (zero-config for dev).
	var secret []byte
	if envSecret := os.Getenv("JWT_SECRET"); envSecret != "" {
		if len(envSecret) < 32 {
			log.Fatalf("Configuration error: JWT_SECRET must be at least 32 characters (got %d).\n"+
				"  Generate one with: openssl rand -base64 32\n"+
				"  Then set it in your environment or docker-compose.yml.", len(envSecret))
		}
		secret = []byte(envSecret)
	} else {
		secret, err = authRepo.GetOrCreateJWTSecret()
		if err != nil {
			log.Fatalf("Failed to initialize JWT secret: %v", err)
		}
	}
	auth.InitJWTSecret(secret)
	// Refuse access tokens issued before the account's last password change
	// (or of a deleted account). Fails closed on a database error.
	auth.SetSessionCheck(func(userID int64, issuedAt time.Time) bool {
		validAfter, err := authRepo.SessionsValidAfter(userID)
		return err == nil && issuedAt.Unix() >= validAfter
	})

	// Clean expired refresh tokens on startup
	if err := authRepo.CleanExpiredTokens(); err != nil {
		log.Printf("Warning: failed to clean expired tokens: %v", err)
	}

	// Initialize AES-256 encryption key for DB credentials
	encKey, keySource, err := authRepo.LoadEncryptionKey(dbPath)
	if err != nil {
		log.Fatalf("Failed to initialize encryption key: %v", err)
	}
	log.Printf("Encryption key: %s", keySource)

	// Initialize random API prefix (non-guessable URL)
	apiPrefix, err := authRepo.GetOrCreateAPIPrefix()
	if err != nil {
		log.Fatalf("Failed to initialize API prefix: %v", err)
	}

	// Initialize IP whitelist from persisted state
	whitelist := security.NewIPWhitelist()
	whitelist.SetEnabled(authRepo.GetIPWhitelistEnabled())
	if ips, err := authRepo.GetWhitelistedIPs(); err == nil {
		for _, ip := range ips {
			whitelist.AddIP(ip)
		}
	}

	// Auto-provision admin from env vars (Docker/phpMyAdmin-style).
	// Idempotent: skips if the email already exists.
	if adminEmail := os.Getenv("ADMIN_EMAIL"); adminEmail != "" {
		if adminPass := os.Getenv("ADMIN_PASSWORD"); adminPass != "" {
			existing, _ := authRepo.FindByEmail(adminEmail)
			if existing == nil {
				if err := auth.ValidateEmail(adminEmail); err != nil {
					log.Fatalf("Configuration error: ADMIN_EMAIL is invalid — %v.", err)
				}
				if err := auth.ValidatePassword(adminPass); err != nil {
					log.Fatalf("Configuration error: ADMIN_PASSWORD is invalid — %v.\n"+
						"  Requirements: at least 10 characters, with uppercase, lowercase, digit, and special character.\n"+
						"  Example: Test1234!@", err)
				}
				hashed, err := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
				if err != nil {
					log.Fatalf("Failed to hash admin password: %v", err)
				}
				if _, err := authRepo.CreateUser(adminEmail, string(hashed), "admin"); err != nil {
					log.Fatalf("Failed to create admin user: %v", err)
				}
				log.Printf("Auto-provisioned admin user: %s", adminEmail)
			}
		}
	}

	// Create database service (shared between auto-connect and router)
	dbService := service.NewDatabaseService()
	dbService.StartCleanup()
	defer dbService.Shutdown()

	// Pre-configured database connections from env vars (Docker/phpMyAdmin-style).
	// Supports all 3 types simultaneously: MYSQL_HOST, POSTGRES_HOST, MONGO_HOST, etc.
	type dbEnvConfig struct {
		envPrefix   string
		dbType      string
		defaultPort int
		defaultUser string
	}
	dbConfigs := []dbEnvConfig{
		{"MYSQL", "mysql", 3306, "root"},
		{"POSTGRES", "postgresql", 5432, "postgres"},
		{"MONGO", "mongodb", 27017, ""},
	}

	var preconfigs []service.PreconfiguredDB
	for _, cfg := range dbConfigs {
		host := os.Getenv(cfg.envPrefix + "_HOST")
		if host == "" {
			continue
		}
		port := cfg.defaultPort
		if p := os.Getenv(cfg.envPrefix + "_PORT"); p != "" {
			if v, err := strconv.Atoi(p); err == nil && v > 0 {
				port = v
			}
		}
		user := cfg.defaultUser
		if u := os.Getenv(cfg.envPrefix + "_USER"); u != "" {
			user = u
		}
		password := os.Getenv(cfg.envPrefix + "_PASSWORD")

		preconfigs = append(preconfigs, service.PreconfiguredDB{
			Type:     cfg.dbType,
			Host:     host,
			Port:     port,
			User:     user,
			Password: password,
		})
	}
	dbService.SetPreconfigured(preconfigs)

	apiHandler := api.NewRouter(authRepo, whitelist, encKey, apiPrefix, dbService)
	frontend := FrontendHandler(apiPrefix)

	// Serve API routes under /{prefix}/api/, everything else is the React SPA
	apiPathPrefix := "/" + apiPrefix + "/api"
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/-/health" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"status":"ok"}`))
			return
		}
		if len(r.URL.Path) >= len(apiPathPrefix) && r.URL.Path[:len(apiPathPrefix)] == apiPathPrefix {
			apiHandler.ServeHTTP(w, r)
			return
		}
		frontend.ServeHTTP(w, r)
	})
	handler := api.SecurityHeaders(mux)

	port := 8080
	if envPort := os.Getenv("PORT"); envPort != "" {
		if p, err := strconv.Atoi(envPort); err == nil && p > 0 {
			port = p
		}
	}

	// TLS support: set TLS_CERT and TLS_KEY env vars to enable HTTPS.
	// When enabled, an HTTP→HTTPS redirect listener runs on port 80.
	tlsCert := os.Getenv("TLS_CERT")
	tlsKey := os.Getenv("TLS_KEY")

	srv := &http.Server{
		Addr:    fmt.Sprintf(":%d", port),
		Handler: handler,
	}

	// Channel to catch OS signals for graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	if tlsCert != "" && tlsKey != "" {
		var redirectSrv *http.Server
		go func() {
			redirectPort := 80
			if envRedirectPort := os.Getenv("HTTP_REDIRECT_PORT"); envRedirectPort != "" {
				if p, err := strconv.Atoi(envRedirectPort); err == nil && p > 0 {
					redirectPort = p
				}
			}
			redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				target := fmt.Sprintf("https://%s%s", r.Host, r.RequestURI)
				http.Redirect(w, r, target, http.StatusMovedPermanently)
			})
			redirectSrv = &http.Server{
				Addr:    fmt.Sprintf(":%d", redirectPort),
				Handler: redirect,
			}
			log.Printf("HTTP→HTTPS redirect on :%d", redirectPort)
			if err := redirectSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("Warning: HTTP redirect listener failed: %v", err)
			}
		}()

		fmt.Printf("socAdmin server running on https://localhost:%d (TLS)\n", port)
		go func() {
			if err := srv.ListenAndServeTLS(tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
				log.Fatalf("Server error: %v", err)
			}
		}()

		sig := <-quit
		log.Printf("Received %s, shutting down...", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if redirectSrv != nil {
			redirectSrv.Shutdown(ctx)
		}
		if err := srv.Shutdown(ctx); err != nil {
			log.Fatalf("Forced shutdown: %v", err)
		}
	} else {
		fmt.Printf("socAdmin server running on http://localhost:%d\n", port)
		go func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("Server error: %v", err)
			}
		}()

		sig := <-quit
		log.Printf("Received %s, shutting down...", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Fatalf("Forced shutdown: %v", err)
		}
	}

	log.Println("Server stopped gracefully")
}

// restrictDBFiles makes the database readable by its owner only: it holds the
// accounts and the saved connections. SQLite creates the -wal and -shm files
// with the mode of the database, so fixing the database first covers them.
func restrictDBFiles(dbPath string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Chmod(dbPath+suffix, 0600)
	}
}
