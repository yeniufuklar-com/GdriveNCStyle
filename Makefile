.PHONY: help test test-backend test-frontend build-frontend build bump-auto bump-patch bump-minor bump-major bump-version clean

help:
	@echo "Google Drive Senkronize Aracı - Geliştirme ve Test Komutları"
	@echo "------------------------------------------------------------"
	@echo "  make test           - Tüm testleri (Go + Frontend regresyon) çalıştırır"
	@echo "  make test-backend   - Go birim ve entegrasyon testlerini çalıştırır"
	@echo "  make test-frontend  - Frontend regresyon testlerini çalıştırır"
	@echo "  make build-frontend - Vite ile frontend statik varlıklarını derler"
	@echo "  make build          - Wails üretim ikili dosyasını derler"
	@echo "  make bump-auto      - Akıllı analiz ile sürüm yükseltir (Conventional Commits)"
	@echo "  make bump-patch     - Yama sürümünü artırır (1.0.0 -> 1.0.1)"
	@echo "  make bump-minor     - Minör sürümü artırır (1.0.0 -> 1.1.0)"
	@echo "  make bump-major     - Majör sürümü artırır (1.0.0 -> 2.0.0)"
	@echo "  make bump-version   - Manuel sürüm belirler (Örn: make bump-version V=1.2.0)"
	@echo "  make clean          - Derleme çıktılarını ve geçici dosyaları temizler"

test: test-backend test-frontend

test-backend:
	go test -v -count=1 ./...

test-frontend:
	cd frontend && npm run test:regression

build-frontend:
	cd frontend && npm run build

build:
	wails build

bump-auto:
	powershell -ExecutionPolicy Bypass -File ./scripts/bump_version.ps1 auto

bump-patch:
	powershell -ExecutionPolicy Bypass -File ./scripts/bump_version.ps1 patch

bump-minor:
	powershell -ExecutionPolicy Bypass -File ./scripts/bump_version.ps1 minor

bump-major:
	powershell -ExecutionPolicy Bypass -File ./scripts/bump_version.ps1 major

bump-version:
	powershell -ExecutionPolicy Bypass -File ./scripts/bump_version.ps1 $(V)

clean:
	rm -rf build/bin/ frontend/dist/
