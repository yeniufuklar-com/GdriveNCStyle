.PHONY: help setup-linux test test-backend test-frontend test-simulation build-frontend build build-service build-linux build-windows build-android build-all bump-auto bump-patch bump-minor bump-major bump-version sync-drive clean

ifeq ($(OS),Windows_NT)
	BUMP_CMD = powershell -ExecutionPolicy Bypass -File ./scripts/bump_version.ps1
	SIM_CMD = powershell -ExecutionPolicy Bypass -File ./scripts/run_simulation.ps1
	ANDROID_CMD = powershell -ExecutionPolicy Bypass -File ./scripts/build_android.ps1
else
	BUMP_CMD = bash ./scripts/bump_version.sh
	SIM_CMD = bash ./scripts/run_simulation.sh
	ANDROID_CMD = bash ./scripts/build_android.sh
endif

help:
	@echo "Google Drive Senkronize Aracı - Geliştirme ve Test Komutları (Hibrit)"
	@echo "-------------------------------------------------------------------"
	@echo "  make setup-linux    - Linux Mint / Ubuntu bağımlılıklarını ve Go ortamını kurar"
	@echo "  make test           - Tüm testleri (Go + Frontend regresyon) çalıştırır"
	@echo "  make test-backend   - Go birim ve entegrasyon testlerini çalıştırır"
	@echo "  make test-frontend  - Frontend regresyon testlerini çalıştırır"
	@echo "  make test-simulation- Sandbox simülasyon ve kaos testlerini çalıştırır"
	@echo "  make build-frontend - Vite ile frontend statik varlıklarını derler"
	@echo "  make build          - Wails yerel üretim ikili dosyasını derler"
	@echo "  make build-linux    - Linux Mint / Ubuntu ikili dosyasını derler"
	@echo "  make build-windows  - Windows (.exe) ikili dosyasını derler (Cross-compile)"
	@echo "  make build-android  - Android projesini (Capacitor) senkronize eder ve APK derler"
	@echo "  make build-all      - Hem Linux hem Windows sürümlerini tek seferde derler"
	@echo "  make bump-auto      - Akıllı analiz ile sürüm yükseltir (Conventional Commits)"
	@echo "  make bump-patch     - Yama sürümünü artırır (1.0.0 -> 1.0.1)"
	@echo "  make bump-minor     - Minör sürümü artırır (1.0.0 -> 1.1.0)"
	@echo "  make bump-major     - Majör sürümü artırır (1.0.0 -> 2.0.0)"
	@echo "  make bump-version   - Manuel sürüm belirler (Örn: make bump-version V=1.2.0)"
	@echo "  make sync-drive     - Derleme çıktılarını Google Drive'a (GDriveTools/build/bin/) senkronize eder"
	@echo "  make clean          - Derleme çıktılarını ve geçici dosyaları temizler"

setup-linux:
	bash ./scripts/setup_linux.sh

test: test-backend test-frontend

test-backend:
	go test -v -count=1 ./...

test-frontend:
	cd frontend && npm run test:regression

test-simulation:
	$(SIM_CMD)

build-frontend:
	cd frontend && npm run build

build:
	wails build -trimpath

build-service:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/bin/gdrivetools-service ./cmd/gdrivetools-service
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/bin/GDriveToolsService.exe ./cmd/gdrivetools-service

build-linux:
	bash ./scripts/build_linux.sh

build-windows:
	bash ./scripts/build_windows.sh

build-android:
	$(ANDROID_CMD)

build-all:
	bash ./scripts/build_all.sh


bump-auto:
	$(BUMP_CMD) auto

bump-patch:
	$(BUMP_CMD) patch

bump-minor:
	$(BUMP_CMD) minor

bump-major:
	$(BUMP_CMD) major

bump-version:
	$(BUMP_CMD) $(V)

sync-drive:
	bash ./scripts/sync_build_to_drive.sh

clean:
	rm -rf build/bin/ frontend/dist/

