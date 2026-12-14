#!/usr/bin/env bash
set -e

# ==============================================================================
# GDrive Araçları - Linux Mint & Ubuntu Geliştirme ve Çalışma Ortamı Kurulum Scripti
# ==============================================================================

echo "====================================================================="
echo "   GDrive Araçları (Wails + Go) Linux Mint Ortam Kurulumu"
echo "====================================================================="

# Renk tanımlamaları
GREEN='\033[0;32m'
CYAN='\033[0;36m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
NC='\033[0m' # No Color

# 1. İşletim Sistemi Kontrolü
if [ -f /etc/os-release ]; then
    . /etc/os-release
    echo -e "${CYAN}Tespit Edilen Dağıtım: $PRETTY_NAME ($ID, Kod Adı: $VERSION_CODENAME)${NC}"
else
    echo -e "${YELLOW}Uyarı: /etc/os-release bulunamadı, Debian/Ubuntu tabanlı sistem varsayılıyor.${NC}"
fi

# 2. Gerekli Paketlerin Kurulumu (Sudo gerektirir)
echo -e "\n${CYAN}[1/5] Sistem Bağımlılıkları Kuruluyor (GTK3, WebKit2GTK, Build Araçları, Node.js)...${NC}"

if command -v apt-get >/dev/null 2>&1; then
    sudo apt-get update -y
    
    # Temel derleyiciler ve kütüphaneler
    sudo apt-get install -y \
        build-essential \
        gcc \
        g++ \
        make \
        pkg-config \
        mingw-w64 \
        curl \
        wget \
        git \
        libnotify-bin \
        xdg-utils

    # WebKit2GTK ve GTK3 Geliştirme Paketleri (Wails v2 için zorunlu)
    echo -e "${CYAN}GTK3 ve WebKit2GTK paketleri yükleniyor...${NC}"
    if apt-cache show libwebkit2gtk-4.1-dev >/dev/null 2>&1; then
        sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev
    elif apt-cache show libwebkit2gtk-4.0-dev >/dev/null 2>&1; then
        sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.0-dev
    else
        echo -e "${YELLOW}WebKit geliştirme paketi aranıyor...${NC}"
        sudo apt-get install -y libgtk-3-dev libwebkit2gtk-*
    fi

    # Node.js & NPM Kurulumu
    if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
        echo -e "${CYAN}Node.js ve NPM kuruluyor...${NC}"
        sudo apt-get install -y nodejs npm
    else
        echo -e "${GREEN}Node.js ($(node -v)) ve NPM ($(npm -v)) zaten kurulu.${NC}"
    fi

    # Go (Golang) Kurulumu
    if ! command -v go >/dev/null 2>&1; then
        echo -e "${CYAN}Go (Golang) resmi deposu veya paket yöneticisiyle kuruluyor...${NC}"
        # Ubuntu/Mint depolarındaki golang-go paketini veya güncel sürümü kur
        sudo apt-get install -y golang-go || true
    fi
fi

# 3. Go Ortam Değişkenleri ve PATH Ayarı
echo -e "\n${CYAN}[2/5] Go ve Kullanıcı PATH Ortamı Yapılandırılıyor...${NC}"

GOPATH_DIR="$HOME/go"
mkdir -p "$GOPATH_DIR/bin"
mkdir -p "$HOME/.local/bin"

BASHRC_FILE="$HOME/.bashrc"
PROFILE_FILE="$HOME/.profile"

export_str='
# Go ve Wails Ortam Değişkenleri
export GOPATH="$HOME/go"
export GOROOT="${GOROOT:-/usr/lib/go}"
export PATH="$PATH:$GOPATH/bin:/usr/local/go/bin:$HOME/.local/bin"
'

if [ -f "$BASHRC_FILE" ] && ! grep -q 'GOPATH' "$BASHRC_FILE"; then
    echo "$export_str" >> "$BASHRC_FILE"
    echo -e "${GREEN}~/.bashrc içine Go PATH tanımları eklendi.${NC}"
fi

if [ -f "$PROFILE_FILE" ] && ! grep -q 'GOPATH' "$PROFILE_FILE"; then
    echo "$export_str" >> "$PROFILE_FILE"
    echo -e "${GREEN}~/.profile içine Go PATH tanımları eklendi.${NC}"
fi

# Mevcut oturum için PATH'i güncelle
export GOPATH="$HOME/go"
export PATH="$PATH:$GOPATH/bin:/usr/local/go/bin:$HOME/.local/bin"

if command -v go >/dev/null 2>&1; then
    echo -e "${GREEN}Go başarıyla hazır: $(go version)${NC}"
else
    echo -e "${YELLOW}Uyarı: 'go' doğrudan PATH'te bulunamadı. Lütfen yeni bir terminal açın veya 'source ~/.bashrc' çalıştırın.${NC}"
fi

# 4. Wails CLI v2 Kurulumu
echo -e "\n${CYAN}[3/5] Wails v2 CLI Kurulumu Yapılıyor...${NC}"
if command -v go >/dev/null 2>&1; then
    go install github.com/wailsapp/wails/v2/cmd/wails@latest
    echo -e "${GREEN}Wails CLI kuruldu ($GOPATH/bin/wails).${NC}"
fi

# 5. Frontend Bağımlılıklarının Kurulumu
echo -e "\n${CYAN}[4/5] Frontend Bağımlılıkları Kontrol Ediliyor...${NC}"
PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -d "$PROJECT_ROOT/frontend" ] && command -v npm >/dev/null 2>&1; then
    cd "$PROJECT_ROOT/frontend"
    npm install
    cd "$PROJECT_ROOT"
    echo -e "${GREEN}Frontend bağımlılıkları yüklendi.${NC}"
fi

# 6. Linux Mint Masaüstü Başlatıcı (.desktop) Entegrasyonu
echo -e "\n${CYAN}[5/5] Linux Mint Masaüstü Başlatıcı Entegrasyonu...${NC}"
APPS_DIR="$HOME/.local/share/applications"
mkdir -p "$APPS_DIR"
DESKTOP_SRC="$PROJECT_ROOT/build/linux/GDriveTools.desktop"
# Geliştirme başlatıcısı ayrı bir adla yazılır: .deb paketinin kurduğu
# /usr/share/applications/GDriveTools.desktop ile aynı adı taşırsa onu gölgeler
# ve proje klasörü taşınınca/yeniden adlandırılınca menüden program açılmaz.
DESKTOP_DEST="$APPS_DIR/GDriveTools-dev.desktop"
LEGACY_DEST="$APPS_DIR/GDriveTools.desktop"

# Bu betiğin eski sürümlerinin aynı adla yazdığı başlatıcıyı kaldır
# (yalnızca bir derleme klasörünü gösteriyorsa; kullanıcının kendi dosyasına dokunma).
if [ -f "$LEGACY_DEST" ] && grep -q '^Exec=.*/build/bin/GDriveTools' "$LEGACY_DEST"; then
    rm -f "$LEGACY_DEST"
    echo -e "${YELLOW}Eski geliştirme başlatıcısı kaldırıldı: $LEGACY_DEST${NC}"
fi

if [ -f "$DESKTOP_SRC" ]; then
    cp "$DESKTOP_SRC" "$DESKTOP_DEST"
    # İkon ve binary yollarını dinamik olarak yerel dizine bağla
    sed -i "s|Exec=GDriveTools|Exec=\"$PROJECT_ROOT/build/bin/GDriveTools\"|" "$DESKTOP_DEST"
    sed -i "s|Icon=gdrive-tools|Icon=$PROJECT_ROOT/build/appicon.png|" "$DESKTOP_DEST"
    sed -i "s|^Name=\(.*\)$|Name=\1 (Geliştirme)|" "$DESKTOP_DEST"
    chmod +x "$DESKTOP_DEST"
    command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$APPS_DIR" >/dev/null 2>&1 || true
    echo -e "${GREEN}Geliştirme başlatıcısı oluşturuldu: $DESKTOP_DEST${NC}"
fi

echo -e "\n====================================================================="
echo -e "${GREEN}✨ Kurulum başarıyla tamamlandı!${NC}"
echo -e "Projeyi Linux üzerinde derlemek için:"
echo -e "  ${CYAN}make build${NC} veya ${CYAN}wails build${NC}"
echo -e "Geliştirme modunda canlı çalıştırmak için:"
echo -e "  ${CYAN}wails dev${NC}"
echo "====================================================================="
