#!/usr/bin/env bash
# desktop-shortcut.sh, postinst ve prerm için testler.
# Kök yetkisi gerektirmez; sahte getent/runuser/gio kullanır, gerçek sistem dosyalarına dokunmaz.
# Kullanım: bash scripts/deb/test_desktop_shortcut.sh   (çıkış kodu 0 = hepsi geçti)
set -u

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fail=0
ok()  { echo "  ok   $1"; }
bad() { echo "  FAIL $1"; fail=1; }
check() { if eval "$2"; then ok "$1"; else bad "$1"; fi; }

mkdir -p "$T/bin" "$T/share/gdrive-tools" \
    "$T/home/alice/Masaüstü" "$T/home/alice/.config" \
    "$T/home/bob/Desktop" "$T/home/carol" "$T/home/dave/Desktop" \
    "$T/home/svc/Desktop" "$T/home/nol/Desktop"
printf 'XDG_DESKTOP_DIR="$HOME/Masaüstü"\n' > "$T/home/alice/.config/user-dirs.dirs"
SRC="$T/GDriveTools.desktop"
printf '[Desktop Entry]\nName=GDrive Araçları\nExec=GDriveTools\n' > "$SRC"
printf 'kullanici degistirdi\n' > "$T/home/dave/Desktop/GDriveTools.desktop"

# --- sahte komutlar ---
cat > "$T/bin/getent" <<EOF
#!/bin/sh
cat <<PW
root:x:0:0:root:/root:/bin/bash
svc:x:999:999::$T/home/svc:/bin/sh
alice:x:1000:1000::$T/home/alice:/bin/bash
bob:x:1001:1001::$T/home/bob:/bin/bash
carol:x:1002:1002::$T/home/carol:/bin/bash
dave:x:1003:1003::$T/home/dave:/bin/bash
nol:x:1004:1004::$T/home/nol:/usr/sbin/nologin
nobody:x:65534:65534::/nonexistent:/usr/sbin/nologin
PW
EOF
printf '#!/bin/sh\necho "$@" >> "%s/gio.log"\n' "$T" > "$T/bin/gio"
printf '#!/bin/sh\nexit 0\n' > "$T/bin/update-desktop-database"
cp "$T/bin/update-desktop-database" "$T/bin/gtk-update-icon-cache"
# runuser taklidi: "-u KULLANICI -- komut..." -> komutu çalıştırır, kullanıcıyı kaydeder
cat > "$T/bin/runuser" <<EOF
#!/bin/sh
shift; echo "\$1" >> "$T/runuser.log"; shift; shift
exec "\$@"
EOF
chmod +x "$T/bin/"*

run_helper() { PATH="$T/bin:$PATH" GDRIVE_DESKTOP_SRC="$SRC" "$@" sh "$HERE/desktop-shortcut.sh" "$ACT"; }

echo "[1] add: yerelleştirilmiş masaüstü, varsayılan Desktop, atlanan kullanıcılar"
ACT=add; run_helper env
check "alice (Masaüstü) kısayolu oluştu"     '[ -f "$T/home/alice/Masaüstü/GDriveTools.desktop" ]'
check "içerik paketteki dosyayla aynı"        'cmp -s "$SRC" "$T/home/alice/Masaüstü/GDriveTools.desktop"'
check "çalıştırılabilir izin (755)"           '[ "$(stat -c %a "$T/home/alice/Masaüstü/GDriveTools.desktop")" = 755 ]'
check "bob (~/Desktop) kısayolu oluştu"       '[ -f "$T/home/bob/Desktop/GDriveTools.desktop" ]'
check "carol (masaüstü klasörü yok) atlandı"  '[ ! -e "$T/home/carol/Desktop" ] && [ ! -e "$T/home/carol/GDriveTools.desktop" ]'
check "dave'in mevcut dosyası ezilmedi"       '[ "$(cat "$T/home/dave/Desktop/GDriveTools.desktop")" = "kullanici degistirdi" ]'
check "sistem kullanıcısı (uid<1000) atlandı" '[ ! -e "$T/home/svc/Desktop/GDriveTools.desktop" ]'
check "nologin kullanıcısı atlandı"           '[ ! -e "$T/home/nol/Desktop/GDriveTools.desktop" ]'
check "gio güvenilir işareti denendi"         '[ "$(grep -c "metadata::trusted true" "$T/gio.log")" = 2 ]'

echo "[2] add ikinci kez: değişiklik yok"
printf 'alice degistirdi\n' > "$T/home/alice/Masaüstü/GDriveTools.desktop"
ACT=add; run_helper env
check "mevcut dosya ezilmedi (idempotent)"    '[ "$(cat "$T/home/alice/Masaüstü/GDriveTools.desktop")" = "alice degistirdi" ]'
cp "$SRC" "$T/home/alice/Masaüstü/GDriveTools.desktop"

echo "[3] remove: yalnızca birebir aynı dosyalar silinir"
printf 'bob degistirdi\n' > "$T/home/bob/Desktop/GDriveTools.desktop"
ln -s /etc/hostname "$T/home/carol/link-hedef" 2>/dev/null
mkdir -p "$T/home/carol/Desktop"; ln -s "$SRC" "$T/home/carol/Desktop/GDriveTools.desktop"
ACT=remove; run_helper env
check "alice'in aynı dosyası silindi"         '[ ! -e "$T/home/alice/Masaüstü/GDriveTools.desktop" ]'
check "bob'un değiştirdiği dosya korundu"     '[ "$(cat "$T/home/bob/Desktop/GDriveTools.desktop")" = "bob degistirdi" ]'
check "dave'in dosyası korundu"               '[ -f "$T/home/dave/Desktop/GDriveTools.desktop" ]'
check "sembolik bağa dokunulmadı"             '[ -L "$T/home/carol/Desktop/GDriveTools.desktop" ] && [ -f "$SRC" ]'

echo "[4] kök yolu (fakeroot + runuser taklidi)"
if command -v fakeroot >/dev/null 2>&1; then
    rm -f "$T/runuser.log" "$T/home/bob/Desktop/GDriveTools.desktop" "$T/home/carol/Desktop/GDriveTools.desktop"
    ACT=add; PATH="$T/bin:$PATH" GDRIVE_DESKTOP_SRC="$SRC" fakeroot sh "$HERE/desktop-shortcut.sh" add
    check "runuser alice ve bob için çağrıldı"  '[ "$(sort -u "$T/runuser.log" | tr "\n" " ")" = "alice bob carol " ] || [ "$(sort -u "$T/runuser.log" | tr "\n" " ")" = "alice bob " ]'
    check "kök yolunda kısayol oluştu"          '[ -f "$T/home/alice/Masaüstü/GDriveTools.desktop" ] && [ -f "$T/home/bob/Desktop/GDriveTools.desktop" ]'
else
    echo "  atlandı (fakeroot yok)"
fi

echo "[5] postinst: yalnızca ilk kurulumda kısayol"
printf '#!/bin/sh\necho "$1" >> "%s/helper.log"\n' "$T" > "$T/share/gdrive-tools/desktop-shortcut.sh"
sed "s#/usr/share/gdrive-tools#$T/share/gdrive-tools#g" "$HERE/postinst" > "$T/postinst"
sed "s#/usr/share/gdrive-tools#$T/share/gdrive-tools#g" "$HERE/prerm" > "$T/prerm"
: > "$T/helper.log"
PATH="$T/bin:$PATH" sh "$T/postinst" configure
check "ilk kurulum: add çağrıldı"             '[ "$(cat "$T/helper.log")" = "add" ]'
: > "$T/helper.log"
PATH="$T/bin:$PATH" sh "$T/postinst" configure 2.5.2
check "güncelleme: add çağrılmadı"            '[ ! -s "$T/helper.log" ]'
PATH="$T/bin:$PATH" sh "$T/postinst" abort-upgrade 2.5.2
check "configure dışı eylemde çağrılmadı"     '[ ! -s "$T/helper.log" ]'
check "postinst hata olsa da 0 ile çıkar"     'PATH="$T/bin:$PATH" sh "$T/postinst" configure; [ $? = 0 ]'

cat > "$T/bin/systemctl" <<EOF
#!/bin/sh
echo "\$*" >> "$T/systemctl.log"
if [ "\$1" = "is-active" ]; then
    [ "\${MOCK_SVC_ACTIVE:-0}" = "1" ] && exit 0
    exit 3
fi
exit 0
EOF
chmod +x "$T/bin/systemctl"

: > "$T/systemctl.log"
MOCK_SVC_ACTIVE=1 PATH="$T/bin:$PATH" sh "$T/postinst" configure
check "ilk kurulumda servis restart çağrılmaz" '! grep -q "restart gdrivetools-share.service" "$T/systemctl.log"'

: > "$T/systemctl.log"
MOCK_SVC_ACTIVE=0 PATH="$T/bin:$PATH" sh "$T/postinst" configure 3.6.3
check "pasif serviste güncelleme restart çağırmaz" '! grep -q "restart gdrivetools-share.service" "$T/systemctl.log"'

: > "$T/systemctl.log"
MOCK_SVC_ACTIVE=1 PATH="$T/bin:$PATH" sh "$T/postinst" configure 3.6.3
check "aktif serviste güncelleme restart çağırır" 'grep -qx "restart gdrivetools-share.service" "$T/systemctl.log"'

echo "[6] prerm: yalnızca kaldırmada"
: > "$T/helper.log"
sh "$T/prerm" remove
check "remove: remove çağrıldı"               '[ "$(cat "$T/helper.log")" = "remove" ]'
: > "$T/helper.log"
sh "$T/prerm" upgrade 2.5.4
check "upgrade: çağrılmadı"                   '[ ! -s "$T/helper.log" ]'

echo "[7] sözdizimi"
for f in desktop-shortcut.sh postinst prerm; do
    check "dash -n $f" 'dash -n "$HERE/$f"'
done
check "geçersiz eylem 2 ile çıkar"            'sh "$HERE/desktop-shortcut.sh" yanlis 2>/dev/null; [ $? = 2 ]'

if [ "$fail" = 0 ]; then echo "TÜM TESTLER GEÇTİ"; else echo "BAŞARISIZ TEST VAR"; fi
exit "$fail"
