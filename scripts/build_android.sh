#!/usr/bin/env bash
# scripts/build_android.sh
# GDrive Araçları - Android APK Derleme ve Hazırlama Betiği (Linux Mint / Bash)

set -e

echo "=========================================="
echo "   GDrive Araçları - Android Build (APK)  "
echo "=========================================="

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(dirname "$SCRIPT_DIR")"
FRONTEND_DIR="$ROOT_DIR/frontend"
ANDROID_DIR="$FRONTEND_DIR/android"
BIN_DIR="$ROOT_DIR/build/bin"

mkdir -p "$BIN_DIR"

# 1. Frontend Web Varlıklarını Derle
echo ""
echo "[1/3] Frontend statik varlıkları derleniyor (Vite)..."
cd "$FRONTEND_DIR"
npm run build

# 2. Capacitor Android Senkronizasyonu
echo ""
echo "[2/3] Capacitor Android varlıkları senkronize ediliyor (cap sync)..."
npx cap sync android

# 3. Android Gradle Derlemesi (APK)
echo ""
echo "[3/3] Android APK derleme kontrolü yapılıyor..."
if [ -f "$ANDROID_DIR/gradlew" ]; then
    chmod +x "$ANDROID_DIR/gradlew"
    
    if command -v java >/dev/null 2>&1 && [ -n "${ANDROID_HOME:-$ANDROID_SDK_ROOT}" ]; then
        echo "Gradle assembleDebug başlatılıyor..."
        cd "$ANDROID_DIR"
        ./gradlew assembleDebug
        
        APK_SOURCE="$ANDROID_DIR/app/build/outputs/apk/debug/app-debug.apk"
        if [ -f "$APK_SOURCE" ]; then
            APK_DEST="$BIN_DIR/GDriveTools-debug.apk"
            cp "$APK_SOURCE" "$APK_DEST"
            echo ""
            echo "🎉 BAŞARILI: Android APK üretildi -> $APK_DEST"
        else
            echo "⚠️ Gradle tamamlandı ancak beklenen APK çıktısı bulunamadı."
        fi
    else
        echo ""
        echo "ℹ️ Android SDK veya JDK doğrudan ortam değişkenlerinde bulunamadı."
        echo "✅ Tüm web varlıkları ve Android projesi başarıyla hazırlandı ve eşitlendi:"
        echo "   -> Proje konumu: $ANDROID_DIR"
        echo "💡 Projeyi Android Studio ile açmak veya cihazda çalıştırmak için:"
        echo "   cd frontend && npx cap open android"
    fi
else
    echo "⚠️ Android Gradle projesi ($ANDROID_DIR) bulunamadı."
fi

echo ""
echo "İşlem tamamlandı."
