#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Linux Lokal Derleme ve Paketleme Betiği
#
# Hedef Paket Tipleri:
#   1. Doğrudan Çalıştırılabilir Binary (ELF): build/bin/GDriveTools
#   2. Debian / Ubuntu Kurulum Paketi (.deb): build/bin/GDriveTools_<version>_amd64.deb
#   3. Taşınabilir Portable (.AppImage):       build/bin/GDriveTools_<version>_x86_64.AppImage
#
# Kullanım:
#   bash build_linux_all.sh              # 3 tipi birden derler ve paketler
#   bash build_linux_all.sh --bin        # Yalnızca çalıştırılabilir binary (ELF)
#   bash build_linux_all.sh --deb        # Binary + .deb paketi
#   bash build_linux_all.sh --appimage   # Binary + .AppImage paketi
# ==============================================================================

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT_DIR"

# Sürüm tespiti (app.go)
VERSION=$(grep -oP 'const AppVersion = "\K[0-9]+\.[0-9]+\.[0-9]+' app.go 2>/dev/null || echo "2.4.2")

echo "====================================================================="
echo "   GDrive Araçları - Linux Derleme ve Paketleme (v$VERSION)"
echo "====================================================================="
echo "Hedef Çıktı Tipleri:"
echo "  [1] Bağımsız Çalıştırılabilir Binary (build/bin/GDriveTools)"
echo "  [2] Debian / Ubuntu Kurulum Paketi (.deb)"
echo "  [3] Taşınabilir Portable Linux Paketi (.AppImage)"
echo "====================================================================="
echo ""

# Parametre kontrolü
BUILD_BIN=true
BUILD_DEB=true
BUILD_APPIMAGE=true

if [ "$1" == "--bin" ]; then
    BUILD_DEB=false
    BUILD_APPIMAGE=false
elif [ "$1" == "--deb" ]; then
    BUILD_APPIMAGE=false
elif [ "$1" == "--appimage" ]; then
    BUILD_DEB=false
fi

# 0. Gerekli araç ve kütüphane kontrolleri
echo "[0/4] Geliştirme araçları kontrol ediliyor..."
MISSING_TOOLS=()
for tool in go node npm; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        MISSING_TOOLS+=("$tool")
    fi
done

if [ ${#MISSING_TOOLS[@]} -ne 0 ]; then
    echo "[HATA] Eksik araçlar tespit edildi: ${MISSING_TOOLS[*]}"
    echo "Lütfen gerekli paketleri yükleyin: sudo apt install -y golang nodejs npm"
    exit 1
fi

# Wails CLI PATH kontrolü
export PATH="$HOME/go/bin:$PATH"
if ! command -v wails >/dev/null 2>&1; then
    echo "[UYARI] Wails CLI PATH üzerinde bulunamadı, Go bin kontrol ediliyor..."
    if [ ! -f "$HOME/go/bin/wails" ]; then
        echo "Wails CLI kuruluyor: go install github.com/wailsapp/wails/v2/cmd/wails@latest"
        go install github.com/wailsapp/wails/v2/cmd/wails@latest
    fi
fi

# 1. Frontend Derlemesi (Vite Production Build)
echo ""
echo "[1/4] Frontend Derleniyor (Vite Production Build)..."
(
    cd frontend
    if [ ! -d "node_modules" ]; then
        echo "npm bağımlılıkları kuruluyor..."
        npm install
    fi
    npm run build
)

# 2. Linux Binary (ELF) Derlemesi
echo ""
echo "[2/4] Linux Binary Derleniyor (build/bin/GDriveTools)..."

# Mevcut ayarları korumak için geçici yedekleme
BACKUP_DIR=$(mktemp -d 2>/dev/null || mktemp -d -t 'gdrive_bak')
for f in config.json token.json credentials.json remote_profiles.json accounts.json favorites.json; do
    if [ -f "build/bin/$f" ]; then
        cp "build/bin/$f" "$BACKUP_DIR/$f"
    elif [ -f "$f" ]; then
        cp "$f" "$BACKUP_DIR/$f"
    fi
done

# Wails derlemesi (Frontend zaten derlendiği için -s ile atlanır)
if command -v wails >/dev/null 2>&1; then
    wails build -platform linux/amd64 -tags webkit2_41 -s -ldflags "-extldflags '-Wl,--allow-shlib-undefined'"
elif [ -f "$HOME/go/bin/wails" ]; then
    "$HOME/go/bin/wails" build -platform linux/amd64 -tags webkit2_41 -s -ldflags "-extldflags '-Wl,--allow-shlib-undefined'"
else
    echo "Standart Go derleyicisi kullanılıyor..."
    go build -tags desktop,production,webkit2_41 -ldflags "-extldflags '-Wl,--allow-shlib-undefined'" -o build/bin/GDriveTools .
fi

chmod +x build/bin/GDriveTools

# Dil dosyalarını ve ayarları geri yükle
mkdir -p build/bin/lang
if [ -d "lang" ]; then
    cp -r lang/* build/bin/lang/ 2>/dev/null || true
fi

for f in config.json token.json credentials.json remote_profiles.json accounts.json favorites.json; do
    if [ -f "$BACKUP_DIR/$f" ]; then
        cp "$BACKUP_DIR/$f" "build/bin/$f"
    fi
done
rm -rf "$BACKUP_DIR"

echo "  -> [OK] Çalıştırılabilir dosya hazır: build/bin/GDriveTools"

# 3. Debian / Ubuntu (.deb) Paketi
if [ "$BUILD_DEB" = true ]; then
    echo ""
    echo "[3/4] Debian / Ubuntu (.deb) Paketi Hazırlanıyor..."
    if command -v dpkg-deb >/dev/null 2>&1; then
        bash scripts/package_deb.sh
        echo "  -> [OK] .deb paketi hazır: $(ls -1 build/bin/*.deb 2>/dev/null | head -n 1)"
    else
        echo "[UYARI] dpkg-deb bulunamadı (.deb paketi atlandı). Yüklemek için: sudo apt install dpkg"
    fi
fi

# 4. Linux Taşınabilir (.AppImage) Paketi
if [ "$BUILD_APPIMAGE" = true ]; then
    echo ""
    echo "[4/4] Linux Taşınabilir (.AppImage) Paketi Hazırlanıyor..."
    bash scripts/package_appimage.sh
    echo "  -> [OK] .AppImage paketi hazır: $(ls -1 build/bin/*.AppImage 2>/dev/null | head -n 1)"
fi

echo ""
echo "====================================================================="
echo "✨ Linux Derleme ve Paketleme İşlemleri Başarıyla Tamamlandı!"
echo "====================================================================="
echo "Çıktılar:"
[ -f "build/bin/GDriveTools" ] && echo "  - 1. Binary (ELF):     build/bin/GDriveTools"
ls -1 build/bin/*.deb 2>/dev/null | while read -r deb; do
    echo "  - 2. Debian Paketi:    $deb"
done
ls -1 build/bin/*.AppImage 2>/dev/null | while read -r appimg; do
    echo "  - 3. Portable AppImage: $appimg"
done
echo "====================================================================="
