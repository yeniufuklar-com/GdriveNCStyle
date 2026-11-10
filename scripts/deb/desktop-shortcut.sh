#!/bin/sh
# GDrive Araçları - masaüstü kısayolu yardımcısı (deb postinst/prerm tarafından çağrılır)
#
# Kullanım: desktop-shortcut.sh add|remove
#
# add:    Ev dizini olan her gerçek kullanıcının masaüstü klasörüne GDriveTools.desktop kopyalar.
#         Masaüstü klasörü ~/.config/user-dirs.dirs içindeki XDG_DESKTOP_DIR'den okunur
#         (ör. "Masaüstü"), yoksa ~/Desktop kullanılır. Klasör yoksa o kullanıcı atlanır.
#         Dosya zaten varsa (kullanıcı değiştirmiş olabilir) üzerine yazılmaz.
# remove: Yalnızca paketteki dosyayla birebir aynı olan kısayolları siler; kullanıcının
#         değiştirdiği dosyalara dokunmaz.
#
# Güvenlik: Tüm dosya işlemleri root olarak değil, ilgili kullanıcı olarak (runuser) yapılır;
# kullanıcı Desktop klasörünü bir sembolik bağ yapsa bile yetki yükseltemez.
# Hata durumunda paket kurulumu/kaldırması başarısız olmaz (her zaman 0 ile çıkar).

set -u

SRC="${GDRIVE_DESKTOP_SRC:-/usr/share/applications/GDriveTools.desktop}"
NAME="GDriveTools.desktop"
ACTION="${1:-}"

[ -f "$SRC" ] || exit 0

# Gerçek kullanıcılar: UID 1000-59999, ev dizini tanımlı, oturum açabilen kabuk
list_users() {
    getent passwd | awk -F: '$3 >= 1000 && $3 < 60000 && $6 != "" && $7 !~ /(nologin|false)$/ { print $1 ":" $6 }'
}

# $1 = ev dizini -> masaüstü klasörü
desktop_dir_of() {
    home=$1
    desk=""
    cfg="$home/.config/user-dirs.dirs"
    if [ -r "$cfg" ]; then
        line=$(grep '^XDG_DESKTOP_DIR=' "$cfg" | tail -n 1)
        val=${line#XDG_DESKTOP_DIR=}
        val=$(printf '%s' "$val" | sed -e 's/^"//' -e 's/"$//')
        case "$val" in
            '$HOME'/*) desk="$home/${val#\$HOME/}" ;;
            /*) desk="$val" ;;
        esac
    fi
    [ -n "$desk" ] || desk="$home/Desktop"
    printf '%s' "$desk"
}

# $1 = kullanıcı, kalan argümanlar = komut. root ise kullanıcı olarak çalıştırır.
as_user() {
    u=$1
    shift
    if [ "$(id -u)" = "0" ]; then
        runuser -u "$u" -- "$@"
    else
        "$@"
    fi
}

add_for() {
    user=$1
    desk=$(desktop_dir_of "$2")
    [ -d "$desk" ] || return 0
    target="$desk/$NAME"
    if [ -e "$target" ] || [ -L "$target" ]; then
        return 0
    fi
    as_user "$user" install -m 755 "$SRC" "$target" || return 0
    # Nautilus/GNOME çift tıklamada "güvenilmeyen başlatıcı" uyarısı vermesin (oturum yoksa sessizce atlanır).
    as_user "$user" timeout 10 gio set "$target" metadata::trusted true >/dev/null 2>&1 || true
}

remove_for() {
    user=$1
    desk=$(desktop_dir_of "$2")
    target="$desk/$NAME"
    [ -f "$target" ] || return 0
    [ -L "$target" ] && return 0
    cmp -s "$SRC" "$target" || return 0
    as_user "$user" rm -f "$target" || true
}

case "$ACTION" in
    add) fn=add_for ;;
    remove) fn=remove_for ;;
    *)
        echo "kullanım: $0 add|remove" >&2
        exit 2
        ;;
esac

list_users | while IFS=: read -r user home; do
    [ -d "$home" ] || continue
    "$fn" "$user" "$home"
done

exit 0
