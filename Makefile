# socAdmin — Makefile

export PATH := $(shell go env GOPATH)/bin:$(PATH)

BACK_PORT    = 8080
FRONT_PORT   = 5173
GIT_VERSION := $(shell git describe --tags --exact-match 2>/dev/null || echo "dev")

# Recent distros (Ubuntu 24.04+, Debian 13) only ship WebKitGTK 4.1:
# Wails must be told, or the Manager build fails on Linux.
WAILS_TAGS  := $(if $(filter Linux,$(shell uname -s)),-tags webkit2_41,)

# --- All : build tout + lance le Manager ---
all: build manager
	@echo ""
	@echo "✓ socAdmin built    → bin/socadmin"
	@echo "✓ Manager built     → manager/build/bin/"
	@echo ""
	@echo "Launching socAdmin Manager..."
	@open "manager/build/bin/Soca Manager.app" 2>/dev/null || manager/build/bin/soca-manager 2>/dev/null || echo "Run: open \"manager/build/bin/Soca Manager.app\""

# --- Start : lance le Manager (qui gère tout) ---
start:
	@echo "Launching socAdmin Manager..."
	@open "manager/build/bin/Soca Manager.app" 2>/dev/null || manager/build/bin/soca-manager 2>/dev/null || echo "Manager not built. Run: make all"

# --- Stop : kill backend + ferme le Manager ---
stop:
	@echo "Stopping socAdmin..."
	@lsof -ti :$(BACK_PORT) | xargs kill -9 2>/dev/null && echo "Backend stopped  (:$(BACK_PORT))" || echo "Backend not running"
	@pkill -f "[s]oca-manager" 2>/dev/null && echo "Manager stopped" || echo "Manager not running"
	@# Wails turns SIGTERM into a window close, which only hides the Manager: force it.
	@sleep 2; pkill -9 -f "[s]oca-manager" 2>/dev/null || true

# --- Reload : stop tout + clean + rebuild + relance le Manager ---
reload: stop
	@sleep 1
	@rm -rf manager/frontend/dist manager/build/bin
	@$(MAKE) build
	@$(MAKE) manager
	@$(MAKE) start

# --- Build : compile socAdmin (backend + frontend embed) ---
build:
	@echo "Building frontend..."
	cd frontend && APP_VERSION=$(GIT_VERSION) npm run build
	@echo "Building backend..."
	go build -o bin/socadmin .
	@echo "Build done → bin/socadmin"

# --- Install les dépendances ---
# --- Linux : installe le helper root une fois (plus de mot de passe à chaque action) ---
# Le Manager lancé depuis le repo passe sinon par pkexec à chaque start/stop.
# La règle sudoers ne vaut que pour l'utilisateur courant. Relancer après une
# modification de build/linux/soca-helper.
install-helper:
	@sudo install -D -m 755 -o root -g root build/linux/soca-helper /usr/lib/soca-manager/soca-helper
	@echo '$(USER) ALL=(root) NOPASSWD: /usr/lib/soca-manager/soca-helper' > /tmp/soca-manager-sudoers
	@sudo visudo -cf /tmp/soca-manager-sudoers >/dev/null
	@sudo install -m 440 -o root -g root /tmp/soca-manager-sudoers /etc/sudoers.d/soca-manager
	@rm -f /tmp/soca-manager-sudoers
	@echo "Helper installé : plus de mot de passe pour start/stop/install des SGBD."

install:
	go mod download
	cd frontend && npm install
	cd manager/frontend && npm install

# --- Check / Lint ---
check:
	go vet ./...
	cd frontend && npx tsc -b
	cd manager && go vet ./...

# --- Tests ---
test:
	go test $$(go list ./... | grep -v node_modules) -count=1
	cd frontend && npx vitest run

# --- Manager : build l'app desktop Wails ---
manager:
	@echo "Building socAdmin Manager ($(GIT_VERSION))..."
	cd manager && wails build $(WAILS_TAGS) -ldflags "-X main.version=$(GIT_VERSION)"
	@echo "Manager built → manager/build/bin/"

manager-dev:
	@echo "Starting socAdmin Manager (dev mode)..."
	cd manager && wails dev

# --- Package : build les installateurs par plateforme ---
# Usage : make package-macos VERSION=1.0.0
VERSION ?= 1.0.0

package-macos:
	chmod +x build/macos/package.sh
	./build/macos/package.sh $(VERSION)

package-windows:
	chmod +x build/windows/package.sh
	./build/windows/package.sh $(VERSION)

package-linux:
	chmod +x build/linux/package.sh
	./build/linux/package.sh $(VERSION)

package-all: package-macos package-windows package-linux

# --- Clean ---
clean:
	rm -rf bin/
	rm -rf frontend/dist/
	rm -rf manager/build/bin/
	rm -rf build/*/dist/
	
clean-db:	stop
	rm ~/.socadmin/socadmin.db

# --- Status ---
status:
	@if lsof -ti :$(BACK_PORT) >/dev/null 2>&1; then echo "Backend:  running (:$(BACK_PORT), PID $$(lsof -ti :$(BACK_PORT) | head -1))"; else echo "Backend:  stopped"; fi
	@if lsof -ti :$(FRONT_PORT) >/dev/null 2>&1; then echo "Frontend: running (:$(FRONT_PORT), PID $$(lsof -ti :$(FRONT_PORT) | head -1))"; else echo "Frontend: stopped"; fi

# --- Push : git add, commit et push en une commande ---
# Usage : make push m="feat: mon message de commit"
push:
	@if [ -z "$(m)" ]; then echo "Usage: make push m=\"your commit message\""; exit 1; fi
	git add -A
	git commit -m "$(m)"
	git push

.PHONY: all start stop reload build install install-helper check test clean status push manager manager-dev package-macos package-windows package-linux package-all
