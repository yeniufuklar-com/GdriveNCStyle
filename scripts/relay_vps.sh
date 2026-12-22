#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# GDriveTools Bulut Röle Sunucusu (rclone-worker) — SSH & Yönetim Betiği
#
# Kullanım:
#   relay_vps.sh ssh                        # Doğrudan etkileşimli SSH
#   relay_vps.sh status                     # Servis durumları, RAM ve disk özeti
#   relay_vps.sh logs [N]                   # Canlı log akışı (-f) veya son N satır
#   relay_vps.sh restart                    # Servisleri yeniden başlat + /health testi
#   relay_vps.sh health                     # Dış HTTPS /health kontrolü
#   relay_vps.sh deploy [binary_yolu] [--force-version] [--allow-active-jobs]
#       gdrivetools-relay ikilisini güvenle günceller: sürüm ve sunucu ön
#       denetimi, yedek, /health testi; hata olursa eski ikiliye döner.
#       --force-version     : ikilinin sürümü kaynaktakinden farklı olsa da gönder
#       --allow-active-jobs : süren kopyalar kesilsin (yeniden başlayınca devam eder)
#   relay_vps.sh rollback                   # En yeni yedekteki ikiliye geri dön
#   relay_vps.sh upload <yerel> [uzak_yol]  # scp ile dosya yükle
#   relay_vps.sh download <uzak> [yerel]    # scp ile dosya indir
#   relay_vps.sh reset-supervisor           # Sunucuda Supervisor parolasını sıfırla
#   relay_vps.sh exec "<komut>"             # Sunucuda tek komut çalıştır
#
# Ayarlar: relay_vps.env.example dosyasını relay_vps.local.env adıyla kopyalayın
# (git'e girmez) ya da RELAY_VPS_ENV ile başka bir dosya gösterin.
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${RELAY_VPS_ENV:-$SCRIPT_DIR/relay_vps.local.env}"

if [[ -f "$ENV_FILE" ]]; then
    # shellcheck disable=SC1090
    source "$ENV_FILE"
fi

VPS_HOST="${RELAY_VPS_HOST:-}"
VPS_USER="${RELAY_VPS_USER:-}"
VPS_PORT="${RELAY_VPS_SSH_PORT:-22}"
VPS_KEY="${RELAY_VPS_KEY:-$HOME/.ssh/id_ed25519_gdrivetools_relay}"
RELAY_PORT="${RELAY_PORT:-8443}"
DEFAULT_BIN="${RELAY_LOCAL_BIN:-$SCRIPT_DIR/../build/bin/gdrivetools-relay}"

SSH_OPTS=(
    -i "$VPS_KEY"
    -p "$VPS_PORT"
    -o StrictHostKeyChecking=accept-new
    -o ServerAliveInterval=30
    -o ServerAliveCountMax=3
)

SCP_OPTS=(
    -i "$VPS_KEY"
    -P "$VPS_PORT"
    -o StrictHostKeyChecking=accept-new
)

CMD="${1:-ssh}"
shift || true

case "$CMD" in
    -h|--help|help) ;;
    *)
        for name in RELAY_VPS_HOST RELAY_VPS_USER; do
            if [[ -z "${!name:-}" ]]; then
                echo "Hata: $name tanımlı değil. $ENV_FILE dosyasını kontrol edin." >&2
                exit 1
            fi
        done
        ;;
esac

# Sunucuda root olarak çalışan bölüm (deploy ve rollback). Borudan okutulmaz,
# dosya olarak yüklenip sağlaması doğrulanır: yarım inen betik çalışamaz.
remote_script() {
    cat <<'REMOTE'
#!/usr/bin/env bash
set -euo pipefail

mode="$1" work="$2" expect="${3:-}" allow="${4:-0}"
R="${RELAY_DEPLOY_ROOT:-}" # yalnızca testler tanımlar; gerçek sunucuda boş
HEALTH_TIMEOUT="${RELAY_DEPLOY_HEALTH_TIMEOUT:-60}"
TARGET="$R/usr/local/bin/gdrivetools-relay"
PREV="$TARGET.prev"
ENVF="$R/etc/gdrivetools-relay/relay.env"
BACKUP_ROOT="$R/var/lib/gdrivetools-relay-backups"
SERVICE=gdrivetools-relay
NAME_RE='^relay-backup-[0-9]{8}-[0-9]{6}-[0-9]{9}$'
STOPPED=0 DONE=0 LOCKED=0 LINKED=0 BACKUP="" PARTIAL="" LOG="" OLD_VERSION=""

[[ "$work" == /?* && -f "$work/remote.sh" ]] || { echo "Hata: geçersiz çalışma dizini." >&2; exit 1; }
: > "$work/.lock" # istemci, betik çalışırken dizini silmesin

# Bağlantı kopmuşsa yazma başarısız olur; bu işi yarıda bırakmamalı.
say() {
    printf '%s\n' "$*" 2>/dev/null || true
    if [[ -n "$LOG" ]]; then printf '%s\n' "$*" >> "$LOG" 2>/dev/null || true; fi
}
die() { say "Hata: $1"; exit "${2:-1}"; }

env_value() { # relay.env içindeki son atama
    local v
    v="$(sed -n "s/^[[:space:]]*$1[[:space:]]*=//p" "$ENVF" | tail -n 1 | tr -d '\r' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
    if [[ ${#v} -ge 2 && ( "$v" == \"*\" || "$v" == \'*\' ) ]]; then v="${v:1:${#v}-2}"; fi
    printf '%s' "$v"
}

health_url() {
    local listen host port scheme=http
    listen="$(env_value RELAY_LISTEN)"
    listen="${listen:-0.0.0.0:8443}"
    port="${listen##*:}" host="${listen%:*}"
    case "$host" in ""|0.0.0.0|"[::]") host=127.0.0.1 ;; esac
    if [[ -n "$(env_value RELAY_TLS_CERT)" && -n "$(env_value RELAY_TLS_KEY)" ]]; then scheme=https; fi
    printf '%s://%s:%s/health' "$scheme" "$host" "$port"
}

probe_health() { curl -k -sS --max-time 5 "$(health_url)" 2>/dev/null; }

body_version() {
    printf '%s' "$1" | grep -o '"version":"[^"]*"' | head -n 1 | cut -d'"' -f4
}

wait_healthy() { # beklenen sürüm (boşsa herhangi biri)
    local want="$1" got body deadline=$((SECONDS + HEALTH_TIMEOUT))
    while :; do
        if systemctl is-active --quiet "$SERVICE" && body="$(probe_health)" && got="$(body_version "$body")" && [[ -n "$got" ]] &&
            [[ -z "$want" || "$got" == "$want" ]]; then
            say "/health yanıt veriyor: sürüm $got"
            if [[ "$body" == *'"rclone_ok":false'* ]]; then
                say "UYARI: röle ayakta ama rclone'a ulaşamıyor (rclone_ok=false); kopyalar çalışmaz. gdrivetools-rclone servisini kontrol edin."
            fi
            return 0
        fi
        if (( SECONDS >= deadline )); then return 1; fi
        sleep 1
    done
}

list_backups() { # yalnızca bu betiğin adlandırdığı dizinler, eskiden yeniye
    find "$BACKUP_ROOT" -mindepth 1 -maxdepth 1 -type d -name 'relay-backup-*' -printf '%f\n' 2>/dev/null |
        grep -E "$NAME_RE" | sort || true
}

prune_backups() {
    local all=() i
    mapfile -t all < <(list_backups)
    for ((i = 0; i < ${#all[@]} - 5; i++)); do
        if [[ "$BACKUP_ROOT/${all[i]}" != "$BACKUP" ]]; then
            rm -rf -- "${BACKUP_ROOT:?}/${all[i]:?}" || say "Uyarı: eski yedek silinemedi: ${all[i]}"
        fi
    done
}

recover() {
    say "İşlem tamamlanamadı; önceki ikiliye dönülüyor..."
    systemctl stop "$SERVICE" || true
    if (( LINKED )) && [[ -e "$PREV" && ! "$PREV" -ef "$TARGET" ]]; then
        mv -f "$PREV" "$TARGET" || say "DİKKAT: eski ikili geri konamadı; kopyası: $PREV"
    fi
    systemctl reset-failed "$SERVICE" 2>/dev/null || true
    systemctl start "$SERVICE" || true
    if wait_healthy "$OLD_VERSION"; then
        say "Önceki sürüm yeniden çalışıyor."
    else
        say "DİKKAT: önceki sürümün sağlığı doğrulanamadı; sunucuyu elle kontrol edin."
    fi
    say "--- $SERVICE son 20 log satırı ---"
    say "$(journalctl -u "$SERVICE" -n 20 --no-pager 2>&1 | sed -E 's/(PAROLASI: ).*/\1[gizlendi]/' || true)"
    if [[ -n "$BACKUP" ]]; then
        say "Yedek: $BACKUP (veritabanı kendiliğinden GERİ YÜKLENMEDİ)"
    fi
}

cleanup() {
    local rc=$?
    set +e
    trap '' HUP PIPE INT TERM
    trap - EXIT
    if (( STOPPED && !DONE )); then
        recover
        (( rc )) || rc=1
    fi
    # Kilit alınmadıysa bu dosyalar süren başka bir işindir. Geri konamayan
    # eski ikilinin kopyası (.prev) silinmez.
    if (( LOCKED )); then
        if (( DONE )) || [[ "$PREV" -ef "$TARGET" ]]; then rm -f -- "${PREV:?}"; fi
        rm -f -- "${TARGET:?}.new"
    fi
    if [[ -n "$PARTIAL" ]]; then rm -rf -- "${PARTIAL:?}"; fi
    rm -rf -- "${work:?}"
    exit "$rc"
}

# Kopan SSH oturumu işi kesmez: betik bitirir ya da geri alır. Durdurma sinyali
# geri almayı tetikler.
trap '' HUP PIPE
trap 'exit 130' INT
trap 'exit 143' TERM
trap cleanup EXIT

[[ -f "$TARGET" ]] || die "sunucuda kurulu gdrivetools-relay yok. İlk kurulum için scripts/install_relay_server.sh kullanın."
[[ -r "$ENVF" ]] || die "$ENVF okunamadı."

install -d -m 700 "$BACKUP_ROOT"
chmod 700 "$BACKUP_ROOT"
exec 9> "$BACKUP_ROOT/.deploy.lock"
flock -n 9 || die "başka bir deploy/rollback sürüyor."
LOCKED=1

if [[ "$mode" == deploy ]]; then
    rc=0
    out="$(timeout -k 5 120 "$work/gdrivetools-relay" preflight --env-file "$ENVF" 2>&1)" || rc=$?
    say "Ön denetim:"
    say "$out"
    active="$(printf '%s\n' "$out" | sed -n 's/^active_jobs=//p')"
    case "$rc" in
        0) ;;
        3) die "dışa açıklık denetimi reddetti (exposure); hiçbir şey değiştirilmedi. $ENVF dosyasını düzeltin." 3 ;;
        4)
            if [[ "$allow" != 1 ]]; then
                die "sunucuda $active etkin iş var; hiçbir şey değiştirilmedi. Bitmesini bekleyin ya da --allow-active-jobs verin (süren kopyalar kesilir, yeniden başlayınca devam eder)." 4
            fi
            say "Uyarı: $active etkin iş kesilecek; yeniden başlayınca devam edecek."
            ;;
        *) die "ön denetim başarısız (çıkış $rc); hiçbir şey değiştirilmedi." ;;
    esac
    source_bin="$work/gdrivetools-relay"
    data="$(env_value RELAY_DATA_DIR)"
    data="${data:-./relay_data}"
    [[ "$data" == /* ]] || data="$R/${data#./}" # servis "/" dizininde başlar
    # Yanlış dizinle devam etmek, veritabanı olmayan bir "yedek" bırakırdı.
    [[ -f "$data/relay_queue.db" ]] ||
        die "veritabanı bulunamadı: $data/relay_queue.db ($ENVF içindeki RELAY_DATA_DIR değerini kontrol edin); hiçbir şey değiştirilmedi."
else
    latest="$(list_backups | tail -n 1)"
    [[ -n "$latest" && -f "$BACKUP_ROOT/$latest/gdrivetools-relay" ]] || die "geri dönülecek yedek yok."
    BACKUP="$BACKUP_ROOT/$latest"
    source_bin="$BACKUP/gdrivetools-relay"
    expect="$(cat "$BACKUP/version" 2>/dev/null || true)"
    say "Geri dönülecek yedek: $BACKUP (sürüm: ${expect:-bilinmiyor})"
    if cmp -s "$source_bin" "$TARGET"; then say "Not: yedekteki ikili kurulu olanla aynı."; fi
fi

LOG="$BACKUP_ROOT/last-deploy.log"
: > "$LOG"
OLD_VERSION="$(body_version "$(probe_health || true)" || true)"

say "Servis durduruluyor..."
STOPPED=1
systemctl stop "$SERVICE"

if [[ "$mode" == deploy ]]; then
    stamp="relay-backup-$(date -u +%Y%m%d-%H%M%S-%N)"
    PARTIAL="$BACKUP_ROOT/.partial-$stamp"
    mkdir -m 700 "$PARTIAL"
    cp -p "$TARGET" "$PARTIAL/gdrivetools-relay"
    for f in relay_queue.db relay_queue.db-wal relay_queue.db-shm; do
        if [[ -e "$data/$f" ]]; then cp -p "$data/$f" "$PARTIAL/$f"; fi
    done
    [[ -f "$PARTIAL/relay_queue.db" && "$(stat -c %s "$PARTIAL/relay_queue.db")" == "$(stat -c %s "$data/relay_queue.db")" ]] ||
        die "veritabanı yedeği eksik ya da boyutu farklı."
    printf '%s\n' "$OLD_VERSION" > "$PARTIAL/version"
    sync
    mv "$PARTIAL" "$BACKUP_ROOT/$stamp"
    PARTIAL=""
    BACKUP="$BACKUP_ROOT/$stamp"
    say "Yedek alındı: $BACKUP"
    prune_backups
fi

# Eski ikili aynı dizinde sabit bağla tutulur; geri alma yer gerektirmez.
ln -f "$TARGET" "$PREV"
LINKED=1
install -m 755 "$source_bin" "$TARGET.new"
mv -f "$TARGET.new" "$TARGET"

say "Servis başlatılıyor; /health en çok ${HEALTH_TIMEOUT} sn beklenecek..."
systemctl start "$SERVICE"
wait_healthy "$expect" || die "yeni ikili ${HEALTH_TIMEOUT} sn içinde sağlıklı olmadı (beklenen sürüm: ${expect:-herhangi})."
DONE=1
say "Tamam: $SERVICE güncellendi."
REMOTE
}

# Türkçe yerelde [A-Za-z] aralığı "i"/"I" harflerini kapsamaz.
is_safe_path() {
    local LC_ALL=C
    [[ "$1" =~ ^/[A-Za-z0-9._/-]+$ ]]
}

remote_ssh() { ssh "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" "$@"; }

# Sürüm sorusu yerelde yalıtılmış çalışır: "version" bilmeyen eski bir ikili
# sunucu başlatsa bile boş bir dizinde, loopback'te, gerçek rclone'a ulaşmadan
# çalışır ve zaman aşımıyla öldürülür.
local_version() {
    (cd "$1" && env -i PATH="$PATH" HOME="$1" RELAY_DATA_DIR="$1/data" RELAY_LISTEN=127.0.0.1:0 \
        RELAY_RCLONE_URL=http://127.0.0.1:1 \
        timeout -k 2 "${RELAY_VPS_VERSION_TIMEOUT:-10}" "$2" version </dev/null 2>/dev/null)
}

# run_remote <deploy|rollback> <yerel_hazırlık_dizini> <sürüm> <etkin_işe_izin>
run_remote() {
    local mode="$1" stage="$2" version="$3" allow="$4" sums rc=0
    remote_script > "$stage/remote.sh"
    local files=("$stage/remote.sh")
    if [[ "$mode" == deploy ]]; then files+=("$stage/gdrivetools-relay"); fi
    sums="$(cd "$stage" && sha256sum -- "${files[@]##*/}")"

    REMOTE_DIR="$(remote_ssh 'mktemp -d')"
    if ! is_safe_path "$REMOTE_DIR"; then
        REMOTE_DIR=""
        echo "Hata: sunucuda geçici dizin oluşturulamadı." >&2
        return 1
    fi
    scp "${SCP_OPTS[@]}" "${files[@]}" "${VPS_USER}@${VPS_HOST}:${REMOTE_DIR}/"
    remote_ssh "cd $(printf '%q' "$REMOTE_DIR") && printf '%s\n' '$sums' | sha256sum -c --quiet - && chmod 700 -- * && sudo bash $(printf '%q ' "$REMOTE_DIR/remote.sh" "$mode" "$REMOTE_DIR" "$version" "$allow")" || rc=$?
    if [[ $rc -eq 255 ]]; then
        echo "SSH bağlantısı koptu. Sunucudaki işlem kendiliğinden tamamlanır ya da geri alınır;" >&2
        echo "birkaç dakika sonra '$0 status' ve '$0 logs 50' ile kontrol edin" >&2
        echo "(kayıt: /var/lib/gdrivetools-relay-backups/last-deploy.log)." >&2
    fi
    return "$rc"
}

REMOTE_DIR="" STAGE=""
cleanup_local() {
    if [[ -n "$REMOTE_DIR" ]]; then
        # Betik hâlâ çalışıyorsa (.lock) dizini kendisi siler.
        remote_ssh "[ -e $(printf '%q' "$REMOTE_DIR/.lock") ] || rm -rf -- $(printf '%q' "$REMOTE_DIR")" </dev/null >/dev/null 2>&1 || true
    fi
    if [[ -n "$STAGE" ]]; then rm -rf -- "${STAGE:?}"; fi
}

case "$CMD" in
    ssh)
        exec ssh "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" "$@"
        ;;
    exec)
        exec ssh "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" "$@"
        ;;
    status)
        ssh "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" '
            echo "=== Servis Durumları ==="
            for s in gdrivetools-rclone gdrivetools-relay; do
                printf "  %-22s : %s\n" "$s" "$(systemctl is-active "$s" 2>/dev/null || true)"
            done
            echo ""
            echo "=== Bellek (RAM) ==="
            free -h
            echo ""
            echo "=== Disk ==="
            df -h /
            echo ""
            echo "=== Yerel /health ==="
            curl -k -sS --max-time 5 "https://127.0.0.1:'"$RELAY_PORT"'/health" && echo ""
        '
        ;;
    logs)
        if [[ -n "${1:-}" ]]; then
            ssh "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" "sudo journalctl -u gdrivetools-relay -n '$1' --no-pager"
        else
            ssh -t "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" "sudo journalctl -u gdrivetools-relay -n 50 -f"
        fi
        ;;
    restart)
        ssh "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" '
            sudo systemctl restart gdrivetools-rclone gdrivetools-relay
            sleep 1
            systemctl is-active gdrivetools-rclone gdrivetools-relay
            curl -k -sS --max-time 5 "https://127.0.0.1:'"$RELAY_PORT"'/health" && echo ""
        '
        ;;
    health)
        echo "Kontrol: https://${VPS_HOST}:${RELAY_PORT}/health"
        curl -k -sS --max-time 6 "https://${VPS_HOST}:${RELAY_PORT}/health" && echo ""
        ;;
    deploy)
        BIN_PATH="" FORCE=0 ALLOW=0
        for arg in "$@"; do
            case "$arg" in
                --force-version) FORCE=1 ;;
                --allow-active-jobs) ALLOW=1 ;;
                -*) echo "Bilinmeyen seçenek: $arg" >&2; exit 2 ;;
                *)
                    if [[ -n "$BIN_PATH" ]]; then echo "Hata: tek bir ikili verilebilir." >&2; exit 2; fi
                    BIN_PATH="$arg"
                    ;;
            esac
        done
        BIN_PATH="${BIN_PATH:-$DEFAULT_BIN}"
        if [[ ! -f "$BIN_PATH" ]]; then
            echo "Hata: İkili bulunamadı: $BIN_PATH" >&2
            exit 1
        fi
        if [[ "$(head -c 4 -- "$BIN_PATH" | od -An -tx1 | tr -d ' \n')" != 7f454c46 ]]; then
            echo "Hata: Linux ikilisi (ELF) değil: $BIN_PATH" >&2
            exit 1
        fi
        SOURCE_VERSION="$(sed -n 's/^const RelayServerVersion = "\([0-9.]*\)".*/\1/p' "$SCRIPT_DIR/../cmd/gdrivetools-relay/main.go")"
        if [[ -z "$SOURCE_VERSION" ]]; then
            echo "Hata: kaynaktaki RelayServerVersion okunamadı." >&2
            exit 1
        fi
        STAGE="$(mktemp -d)"
        trap cleanup_local EXIT
        cp -- "$BIN_PATH" "$STAGE/gdrivetools-relay"
        chmod 700 "$STAGE/gdrivetools-relay"
        BIN_VERSION="$(local_version "$STAGE" "$STAGE/gdrivetools-relay")" || BIN_VERSION=""
        if [[ ! "$BIN_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
            echo "Hata: ikili sürümünü bildirmiyor (çok eski ya da bu makinede çalışmıyor). Önce derleyin: $BIN_PATH" >&2
            exit 1
        fi
        if [[ "$BIN_VERSION" != "$SOURCE_VERSION" && $FORCE -ne 1 ]]; then
            echo "Hata: ikili sürümü $BIN_VERSION, kaynak sürümü $SOURCE_VERSION. Önce derleyin (ya da --force-version)." >&2
            exit 1
        fi
        echo "Yükleniyor: $BIN_PATH (v$BIN_VERSION) -> ${VPS_USER}@${VPS_HOST}"
        run_remote deploy "$STAGE" "$BIN_VERSION" "$ALLOW"
        ;;
    rollback)
        if [[ $# -gt 0 ]]; then echo "Kullanım: $0 rollback" >&2; exit 2; fi
        STAGE="$(mktemp -d)"
        trap cleanup_local EXIT
        run_remote rollback "$STAGE" "" 0
        ;;
    upload)
        if [[ $# -lt 1 ]]; then
            echo "Kullanım: $0 upload <yerel_dosya> [uzak_yol]" >&2
            exit 2
        fi
        SRC="$1"
        DST="${2:-~}"
        scp "${SCP_OPTS[@]}" "$SRC" "${VPS_USER}@${VPS_HOST}:${DST}"
        ;;
    download)
        if [[ $# -lt 1 ]]; then
            echo "Kullanım: $0 download <uzak_yol> [yerel_yol]" >&2
            exit 2
        fi
        SRC="$1"
        DST="${2:-.}"
        scp "${SCP_OPTS[@]}" "${VPS_USER}@${VPS_HOST}:${SRC}" "$DST"
        ;;
    reset-supervisor)
        ssh -t "${SSH_OPTS[@]}" "${VPS_USER}@${VPS_HOST}" \
            "sudo -u gdrivetools-relay /usr/local/bin/gdrivetools-relay reset-supervisor-password --data-dir /var/lib/gdrivetools-relay"
        ;;
    -h|--help|help)
        sed -n '4,26p' "$0"
        ;;
    *)
        echo "Bilinmeyen komut: $CMD (yardım: $0 --help)" >&2
        exit 2
        ;;
esac
