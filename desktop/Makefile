# NusaShell Desktop (Electron shell) developer tooling.
#
# Run from this directory (`make test`) or from the repository root:
#   make -C desktop test
#
# The shell is a UI wrapper only: the Go core is built separately by the root
# Makefile into bin/ and installed by scripts/install.sh, never bundled here.
# Recipes run under bash (Git Bash on Windows), like the root Makefile.

REPO_ROOT := $(abspath ..)
VERSION := $(shell tr -d '[:space:]' < "$(REPO_ROOT)/VERSION")
GO_LDFLAGS ?= -X main.version=$(VERSION)

# src/runtime.cjs resolves bin/nusashell.exe on Windows, bin/nusashell
# elsewhere; `go build -o` does not add the extension itself.
ifeq ($(OS),Windows_NT)
NUSASHELL_BIN := bin/nusashell.exe
else
NUSASHELL_BIN := bin/nusashell
endif

.PHONY: deps test build-backend dev package dist install

## deps: install the pinned Electron shell dependencies.
deps:
	npm ci

## test: run the Electron shell unit tests without starting a GUI.
test:
	npm test

## build-backend: build the Go core the shell launches in development.
build-backend:
	cd "$(REPO_ROOT)" && go build -ldflags "$(GO_LDFLAGS)" -o "$(NUSASHELL_BIN)" ./cmd/nusashell

## dev: run the shell against a checkout-built core.
dev: build-backend deps
	npm run dev

## package: create an unpacked Electron shell in bin/desktop.
package: deps
	npm run package:dir

## dist: create native Electron shell artifacts in bin/desktop.
dist: deps
	npm run dist

## install: build dist artifacts and install Desktop on this machine.
## Windows runs the NSIS installer per-user (/S); Linux unpacks the
## AppImage into the user data dir like scripts/install.sh; macOS moves
## NusaShell.app into ~/Applications.
ifeq ($(OS),Windows_NT)
install: dist
	@ver=$$(node -p "require('./package.json').version") || exit 1; \
	installer="$(REPO_ROOT)/bin/desktop/NusaShell-Desktop-$$ver-win-x64.exe"; \
	[ -f "$$installer" ] || { echo "make install: $$installer not found"; exit 1; }; \
	echo "make install: $$installer /S"; \
	powershell -NoProfile -Command "exit (Start-Process -Wait -PassThru -FilePath '$$(cygpath -w "$$installer")' -ArgumentList '/S').ExitCode" || exit 1; \
	cd "$(REPO_ROOT)" && ./bin/nusashell.exe serve shortcut || \
		echo "make install: could not update the launcher entry; run: nusashell serve shortcut"
else
install: dist
	@ver=$$(node -p "require('./package.json').version") || exit 1; \
	case "$$(uname -s)" in \
		Darwin) \
			case "$$(uname -m)" in arm64) mac_arch=arm64 ;; *) mac_arch=x64 ;; esac; \
			zip="$(REPO_ROOT)/bin/desktop/NusaShell-Desktop-$$ver-mac-$$mac_arch.zip"; \
			[ -f "$$zip" ] || { echo "make install: $$zip not found"; exit 1; }; \
			tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT; \
			ditto -x -k "$$zip" "$$tmp" || { echo "make install: could not unpack $$zip"; exit 1; }; \
			[ -d "$$tmp/NusaShell.app" ] || { echo "make install: $$zip has no NusaShell.app"; exit 1; }; \
			app="$$HOME/Applications/NusaShell.app"; \
			if pgrep -f "$$app/Contents/MacOS/" >/dev/null 2>&1; then \
				osascript -e 'quit app id "com.jahrulnr.nusashell"' >/dev/null 2>&1 || true; \
				for _ in $$(seq 1 30); do \
					pgrep -f "$$app/Contents/MacOS/" >/dev/null 2>&1 || break; sleep 0.5; \
				done; \
				pgrep -f "$$app/Contents/MacOS/" >/dev/null 2>&1 && \
					{ echo "make install: NusaShell Desktop is running; quit it and re-run"; exit 1; }; \
			fi; \
			mkdir -p "$$HOME/Applications" && rm -rf "$$app" && \
			mv "$$tmp/NusaShell.app" "$$app" && \
			echo "make install: NusaShell Desktop installed to $$app" ;; \
		*) \
			appimage="$(REPO_ROOT)/bin/desktop/NusaShell-Desktop-$$ver-linux-x86_64.AppImage"; \
			[ -f "$$appimage" ] || { echo "make install: $$appimage not found"; exit 1; }; \
			share="$${XDG_DATA_HOME:-$$HOME/.local/share}"; \
			app="$$share/nusashell-desktop"; \
			pgrep -f "$$app/" >/dev/null 2>&1 && \
				{ echo "make install: NusaShell Desktop is running; close it and re-run"; exit 1; }; \
			tmp=$$(mktemp -d) || exit 1; work=$$tmp; \
			trap 'rm -rf "$$tmp" "$$work"' EXIT; \
			chmod +x "$$appimage" && \
			( cd "$$tmp" && "$$appimage" --appimage-extract >/dev/null 2>&1 ) || \
				{ echo "make install: could not unpack $$appimage"; exit 1; }; \
			root="$$tmp/squashfs-root"; \
			{ [ -e "$$root/AppRun" ] && [ -e "$$root/nusashell-desktop" ]; } || \
				{ echo "make install: unexpected AppImage layout"; exit 1; }; \
			mkdir -p "$$share" && work=$$(mktemp -d "$$share/.nusashell-desktop.XXXXXX") || exit 1; \
			[ ! -e "$$app" ] || mv "$$app" "$$work/old" || exit 1; \
			mv "$$root" "$$app" || \
				{ [ ! -e "$$work/old" ] || mv "$$work/old" "$$app"; \
				  echo "make install: could not replace $$app"; exit 1; }; \
			mkdir -p "$$share/applications" "$$share/icons/hicolor/256x256/apps" && \
			exec_arg=$$(printf '%s' "$$app/AppRun" | sed 's/\\/\\\\/g; s/"/\\"/g') && \
			printf '%s\n' \
				'[Desktop Entry]' 'Type=Application' 'Name=NusaShell' \
				'Comment=NusaShell Desktop' "Exec=\"$$exec_arg\" %U" \
				'Icon=nusashell-desktop' 'Terminal=false' 'Categories=Utility;' \
				'StartupWMClass=nusashell-desktop' \
				> "$$share/applications/nusashell-desktop.desktop" && \
			{ [ ! -e "$$app/nusashell-desktop.png" ] || \
				cp -f "$$app/nusashell-desktop.png" "$$share/icons/hicolor/256x256/apps/nusashell-desktop.png"; } && \
			{ command -v gtk-update-icon-cache >/dev/null 2>&1 && \
				gtk-update-icon-cache -f -t "$$share/icons/hicolor" >/dev/null 2>&1 || true; } && \
			{ command -v update-desktop-database >/dev/null 2>&1 && \
				update-desktop-database "$$share/applications" >/dev/null 2>&1 || true; } && \
			echo "make install: NusaShell Desktop installed to $$app" ;; \
	esac
endif
