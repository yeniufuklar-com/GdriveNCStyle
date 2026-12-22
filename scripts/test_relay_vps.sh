#!/usr/bin/env bash
# relay_vps.sh deploy/rollback testleri. Sahte ssh, scp, sudo, systemctl, curl ve
# journalctl geçici bir kök dizinde çalışır; hiçbir gerçek sunucuya bağlanılmaz.
# Sürüm betiği de derleme adımı taklit edilmiş geçici bir kopyada denenir.
set -uo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="${RELAY_VPS_SCRIPT:-$REPO/scripts/relay_vps.sh}"
T="$(mktemp -d)" || exit 1
[[ -n "$T" && -d "$T" ]] || exit 1
trap 'chmod -R u+rwX "${T:?}" 2>/dev/null; rm -rf -- "${T:?}"' EXIT
FAILS=0
VERSION="$(sed -n 's/^const RelayServerVersion = "\([0-9.]*\)".*/\1/p' "$REPO/cmd/gdrivetools-relay/main.go")"
OLD_VERSION="3.11.17"

# ---------------------------------------------------------------- sahte ikili
mkdir -p "$T/stub" "$T/fake" "$T/bins"
cat > "$T/stub/main.go" <<'GO'
package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

var version, health, mode, record string

func main() {
	sub := ""
	if len(os.Args) > 1 {
		sub = os.Args[1]
	}
	if mode == "noversion" { // eski ikili: alt komutu tanımaz, sunucu başlatır
		_ = os.WriteFile(record, []byte(fmt.Sprintf("%s\n%s\n%s\n", os.Getenv("RELAY_DATA_DIR"), os.Getenv("RELAY_LISTEN"), os.Getenv("RELAY_RCLONE_URL"))), 0o600)
		time.Sleep(time.Hour)
	}
	switch sub {
	case "version":
		fmt.Println(version)
	case "health-probe":
		if health == "bad" {
			os.Exit(1)
		}
		fmt.Println(version)
	case "preflight":
		active, _ := strconv.Atoi(os.Getenv("FAKE_ACTIVE"))
		exposure, code := "ok", 0
		if active > 0 {
			code = 4
		}
		if os.Getenv("FAKE_EXPOSED") != "" {
			exposure, code = "RELAY_API_PASS boş", 3
		}
		fmt.Printf("version=%s\nexposure=%s\nactive_jobs=%d\n", version, exposure, active)
		os.Exit(code)
	default:
		os.Exit(2)
	}
}
GO
stub() { # ad sürüm [health] [mode]
    (cd "$T/stub" && CGO_ENABLED=0 GO111MODULE=off go build \
        -ldflags "-X main.version=$2 -X main.health=${3:-ok} -X main.mode=${4:-} -X main.record=$T/record" \
        -o "$T/bins/$1" main.go) || { echo "sahte ikili derlenemedi" >&2; exit 1; }
}
stub good "$VERSION"
stub old "$OLD_VERSION"
stub unhealthy "$VERSION" bad
stub wrong 9.9.9
stub server 0.0.0 ok noversion

# ---------------------------------------------------------------- sahte araçlar
cat > "$T/fake/ssh" <<'SH'
#!/usr/bin/env bash
while [[ $# -gt 0 ]]; do
    case "$1" in -i|-p|-o) shift 2 ;; -t) shift ;; *) break ;; esac
done
shift # kullanıcı@sunucu
printf 'ssh %s\n' "$*" >> "${T:?}/ssh.log"
export TMPDIR="${R:?}/tmp-iI" RELAY_DEPLOY_ROOT="$R" RELAY_DEPLOY_HEALTH_TIMEOUT=3
if [[ -n "${FAKE_CUT:-}" && "$*" == *"bash "*remote.sh* ]]; then
    # Bağlantı, servis durdurulurken kopar: çıktı borusu kapanır, sinyal gelir.
    mkfifo "$T/pipe"
    cat "$T/pipe" >/dev/null & reader=$!
    setsid bash -c "$*" > "$T/pipe" 2>&1 & remote=$!
    echo "$remote" > "$T/remote.pid"
    for _ in $(seq 100); do grep -q '^stop ' "$R/calls" 2>/dev/null && break; sleep 0.1; done
    kill "$reader"; wait "$reader" 2>/dev/null
    kill -"$FAKE_CUT" -- -"$remote" 2>/dev/null
    rm -f -- "${T:?}/pipe"
    exit 255
fi
exec "${FAKE_SHELL:-bash}" -c "$*"
SH
cat > "$T/fake/scp" <<'SH'
#!/usr/bin/env bash
while [[ $# -gt 0 ]]; do
    case "$1" in -i|-P|-o) shift 2 ;; *) break ;; esac
done
dst="${*: -1}"; dst="${dst#*:}"
[[ "$dst" == "${T:?}"/* ]] || { echo "sahte scp: kök dışı hedef" >&2; exit 98; }
set -- "${@:1:$#-1}"
cp -- "$@" "$dst" || exit 1
if [[ -n "${FAKE_CORRUPT:-}" && -f "$dst/gdrivetools-relay" ]]; then echo x >> "$dst/gdrivetools-relay"; fi
SH
cat > "$T/fake/sudo" <<'SH'
#!/usr/bin/env bash
[[ "$1" == bash ]] || { echo "sahte sudo: yalnızca bash" >&2; exit 99; }
exec "$@"
SH
cat > "$T/fake/systemctl" <<'SH'
#!/usr/bin/env bash
cmd="$1"; shift
[[ "${1:-}" == --quiet ]] && shift
printf '%s %s\n' "$cmd" "$*" >> "${R:?}/calls"
case "$cmd" in
    stop) echo inactive > "$R/state"; [[ -n "${FAKE_CUT:-}" ]] && sleep 1 ;;
    start) echo active > "$R/state" ;;
    is-active) [[ "$(cat "$R/state")" == active ]] || exit 3 ;;
esac
exit 0
SH
cat > "$T/fake/curl" <<'SH'
#!/usr/bin/env bash
url="${*: -1}"
printf '%s\n' "$url" >> "${R:?}/urls"
LC_ALL=C
[[ "$url" =~ ^https?://(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9._-]+):[0-9]+/health$ ]] || exit 3
[[ "$(cat "$R/state")" == active ]] || exit 7
bin="$R/usr/local/bin/gdrivetools-relay"
rc=0; v="$("$bin" health-probe 2>/dev/null)" || rc=$?
[[ $rc == 2 ]] && { v="$("$bin" version)"; rc=0; } # gerçek ikili
[[ $rc == 0 ]] || exit 7
ok=true; [[ -n "${FAKE_RCLONE_DOWN:-}" ]] && ok=false
printf '{"ok":true,"rclone_ok":%s,"rclone_version":"v1.0","version":"%s"}\n' "$ok" "$v"
SH
cat > "$T/fake/journalctl" <<'SH'
#!/usr/bin/env bash
echo "FAKE-JOURNAL $*"
echo "İLK KURULUM SUPERVISOR PAROLASI: sentinel-generated (kaydedin)"
SH
chmod +x "$T"/fake/*

# ---------------------------------------------------------------- yardımcılar
export T PATH="$T/fake:$PATH"
# Kullanıcının yereli Türkçe; harf aralıkları orada farklı davranır.
if locale -a 2>/dev/null | grep -qix 'tr_TR.utf-\?8'; then export LANG=tr_TR.UTF-8; fi
printf 'RELAY_VPS_HOST=203.0.113.10\nRELAY_VPS_USER=deploy\n' > "$T/vps.env"

new_server() { # sahte sunucuyu baştan kurar
    chmod -R u+rwX "${T:?}/root" 2>/dev/null
    rm -rf -- "${T:?}/root" "${T:?}/ssh.log" "${T:?}/remote.pid" "${T:?}/record"
    export R="${T:?}/root"
    DATA="$R/var/lib/gdrivetools-relay"
    BACKUPS="$R/var/lib/gdrivetools-relay-backups"
    TARGET="$R/usr/local/bin/gdrivetools-relay"
    mkdir -p "$R/usr/local/bin" "$R/etc/gdrivetools-relay" "$R/tmp-iI" "$DATA"
    cp "$T/bins/old" "$TARGET"
    printf 'RELAY_LISTEN=0.0.0.0:8443\nRELAY_DATA_DIR=%s\nRELAY_API_USER=relay\nRELAY_API_PASS=sentinel-secret\nRELAY_TLS_CERT=/c\nRELAY_TLS_KEY=/k\n' "$DATA" > "$R/etc/gdrivetools-relay/relay.env"
    printf db > "$DATA/relay_queue.db"
    printf wal > "$DATA/relay_queue.db-wal"
    printf shm > "$DATA/relay_queue.db-shm"
    echo active > "$R/state"
    : > "$R/calls"
}

run() { # relay_vps.sh'yi yalıtılmış ayarlarla çalıştırır; OUT ve RC'yi doldurur
    OUT="$(HOME="$T" RELAY_VPS_ENV="${ENVF:-$T/vps.env}" RELAY_VPS_VERSION_TIMEOUT=2 \
        timeout 60 bash "$SCRIPT" "$@" 2>&1)"
    RC=$?
}

check() { # açıklama komut...
    local what="$1"; shift
    if "$@" >/dev/null 2>&1; then return 0; fi
    FAILS=$((FAILS + 1))
    echo "  BAŞARISIZ [$CASE]: $what (rc=${RC:-?})"
    printf '%s\n' "${OUT:-}" | tail -n 8 | sed 's/^/      /'
}
is() { [[ "$1" == "$2" ]]; }
has() { [[ "$OUT" == *"$1"* ]]; }
hasnt() { [[ "$OUT" != *"$1"* ]]; }
running() { cmp -s "$TARGET" "$T/bins/$1" && is "$(cat "$R/state")" active; }
untouched() { running old && ! grep -q '^stop ' "$R/calls"; }
no_leftovers() { [[ -z "$(ls -A "$R/tmp-iI")" && ! -e "$TARGET.prev" && ! -e "$TARGET.new" ]]; }
backups() { find "$BACKUPS" -mindepth 1 -maxdepth 1 -type d -name 'relay-backup-*' 2>/dev/null | sort; }
case_() { CASE="$1"; echo "- $1"; new_server; }

# ---------------------------------------------------------------- senaryolar
case_ "başarılı deploy"
for i in 1 2 3 4 5 6 7; do mkdir -p "$BACKUPS/relay-backup-2020010$i-000000-000000000"; done
mkdir -p "$BACKUPS/elle-yedek" "$BACKUPS/relay-backup-sakla"
run deploy "$T/bins/good"
check "çıkış 0" is "$RC" 0
check "yeni sürüm çalışıyor" running good
check "artık yok" no_leftovers
B="$(backups | grep -v sakla | tail -n 1)"
check "ikili yedeklendi" cmp -s "$B/gdrivetools-relay" "$T/bins/old"
for f in relay_queue.db relay_queue.db-wal relay_queue.db-shm; do check "$f yedeklendi" cmp -s "$B/$f" "$DATA/$f"; done
check "yedek kökü 0700" is "$(stat -c %a "$BACKUPS")" 700
check "5 yedek kaldı" is "$(backups | grep -vc sakla)" 5
check "en eskiler silindi" test ! -e "$BACKUPS/relay-backup-20200103-000000-000000000"
check "yabancı dizinler duruyor" test -d "$BACKUPS/elle-yedek" -a -d "$BACKUPS/relay-backup-sakla"
check "https sağlık adresi" grep -qx 'https://127.0.0.1:8443/health' "$R/urls"
check "gizli değer yazılmadı" hasnt sentinel-secret

for q in '"' "'"; do
    case_ "relay.env tırnaklı değerler ($q)"
    printf 'RELAY_LISTEN=%s0.0.0.0:9443%s\nRELAY_DATA_DIR=%s%s%s\nRELAY_TLS_CERT=%s%s\nRELAY_TLS_KEY=%s/k%s\n' \
        "$q" "$q" "$q" "$DATA" "$q" "$q" "$q" "$q" "$q" > "$R/etc/gdrivetools-relay/relay.env"
    run deploy "$T/bins/good"
    check "çıkış 0" is "$RC" 0
    check "boş TLS sertifikası: http adresi" grep -qx 'http://127.0.0.1:9443/health' "$R/urls"
    check "veritabanı yedekte" cmp -s "$(backups | tail -n 1)/relay_queue.db" "$DATA/relay_queue.db"
done

case_ "relay.env CRLF satır sonlu"
sed -i 's/$/\r/' "$R/etc/gdrivetools-relay/relay.env"
run deploy "$T/bins/good"
check "çıkış 0" is "$RC" 0
check "https sağlık adresi" grep -qx 'https://127.0.0.1:8443/health' "$R/urls"
check "veritabanı yedekte" cmp -s "$(backups | tail -n 1)/relay_queue.db" "$DATA/relay_queue.db"

case_ "veritabanı beklenen yerde yok"
rm -- "${DATA:?}/relay_queue.db"
run deploy "$T/bins/good"
check "reddedildi" test "$RC" -ne 0
check "yolu söylüyor" has "$DATA/relay_queue.db"
check "dokunulmadı" untouched
check "yedek yok" test -z "$(backups)"
check "artık yok" no_leftovers

case_ "yedekteki veritabanı eksik kopyalandı"
printf '#!/usr/bin/env bash\n"%s" "$@" || exit\n[[ "${*: -1}" == */.partial-*/relay_queue.db ]] && : > "${*: -1}"\nexit 0\n' "$(command -v cp)" > "$T/fake/cp"
chmod +x "$T/fake/cp"
run deploy "$T/bins/good"
rm -f -- "${T:?}/fake/cp"
check "hata" test "$RC" -ne 0
check "eski sürüm yeniden başlatıldı" running old
check "bozuk yedek kalmadı" test -z "$(find "$BACKUPS" -mindepth 1 -type d)"
check "artık yok" no_leftovers

case_ "rclone çalışmıyor: uyarır, geri almaz"
FAKE_RCLONE_DOWN=1 run deploy "$T/bins/good"
check "çıkış 0" is "$RC" 0
check "yeni sürüm çalışıyor" running good
check "uyarı" has "rclone_ok=false"

case_ "yanlış sürüm"
run deploy "$T/bins/wrong"
check "reddedildi" test "$RC" -ne 0
check "sürümü söylüyor" has 9.9.9
check "sunucuya hiç bağlanılmadı" test ! -e "$T/ssh.log"
check "dokunulmadı" untouched

case_ "--force-version"
run deploy "$T/bins/wrong" --force-version
check "çıkış 0" is "$RC" 0
check "zorlanan sürüm çalışıyor" running wrong

case_ "version bilmeyen eski ikili"
run deploy "$T/bins/server" --force-version
check "reddedildi" test "$RC" -ne 0
check "derleyin diyor" has derle
check "yalıtılmış veri dizini" bash -c 'sed -n 1p "$1" | grep -q "^/.*/data$" && ! grep -q "^/var/lib" "$1"' _ "$T/record"
check "loopback dinleme" grep -qx '127.0.0.1:0' "$T/record"
check "gerçek rclone'a gitmiyor" grep -qx 'http://127.0.0.1:1' "$T/record"
check "sunucuya hiç bağlanılmadı" test ! -e "$T/ssh.log"

case_ "ELF olmayan dosya"
printf '#!/bin/sh\ntouch %q\n' "$T/ran" > "$T/bins/script"; chmod +x "$T/bins/script"
run deploy "$T/bins/script"
check "reddedildi" test "$RC" -ne 0
check "çalıştırılmadı" test ! -e "$T/ran"

case_ "dışa açıklık reddi"
FAKE_EXPOSED=1 run deploy "$T/bins/good" --allow-active-jobs
check "çıkış 3" is "$RC" 3
check "dokunulmadı" untouched
check "yedek yok" test -z "$(backups)"
check "artık yok" no_leftovers

case_ "etkin iş, bayraksız"
FAKE_ACTIVE=2 run deploy "$T/bins/good"
check "çıkış 4" is "$RC" 4
check "sayıyı söylüyor" has "2 etkin iş"
check "bayrağı söylüyor" has --allow-active-jobs
check "dokunulmadı" untouched
check "artık yok" no_leftovers

case_ "etkin iş, --allow-active-jobs"
FAKE_ACTIVE=2 run deploy --allow-active-jobs "$T/bins/good"
check "çıkış 0" is "$RC" 0
check "yeni sürüm çalışıyor" running good

case_ "sağlama toplamı uyuşmuyor"
FAKE_CORRUPT=1 run deploy "$T/bins/good"
check "reddedildi" test "$RC" -ne 0
check "dokunulmadı" untouched
check "artık yok" no_leftovers

case_ "ilk kurulum"
rm -- "${TARGET:?}"
run deploy "$T/bins/good"
check "reddedildi" test "$RC" -ne 0
check "install betiğine yönlendiriyor" has install_relay_server.sh
check "kurmadı" test ! -e "$TARGET"
check "artık yok" no_leftovers

case_ "yedekleme hatası"
if [[ $EUID -ne 0 ]]; then
    chmod 000 "$DATA/relay_queue.db"
    run deploy "$T/bins/good"
    check "hata" test "$RC" -ne 0
    check "eski sürüm yeniden başlatıldı" running old
    check "yarım yedek yok" test -z "$(find "$BACKUPS" -mindepth 1 -type d)"
    check "artık yok" no_leftovers
fi

case_ "süren deploy varken ikinci deploy"
mkdir -p "$BACKUPS"
cp "$T/bins/wrong" "$TARGET.prev" # süren işin geri dönüş kopyası
: > "$TARGET.new"
exec 8> "$BACKUPS/.deploy.lock"; flock 8
run deploy "$T/bins/good"
exec 8>&-
check "reddedildi" test "$RC" -ne 0
check "dokunulmadı" untouched
check "öteki işin kopyası duruyor" cmp -s "$TARGET.prev" "$T/bins/wrong"
check "öteki işin yeni dosyası duruyor" test -e "$TARGET.new"

case_ "yarım kalmış eski .prev geri yüklenmez"
if [[ $EUID -ne 0 ]]; then
    cp "$T/bins/wrong" "$TARGET.prev"
    chmod 000 "$DATA/relay_queue.db"
    run deploy "$T/bins/good"
    check "hata" test "$RC" -ne 0
    check "eski sürüm çalışıyor" running old
fi

case_ "geri koyma da başarısız"
printf '#!/usr/bin/env bash\n[[ "$1 $2" == "-f $R/usr/local/bin/gdrivetools-relay.prev" ]] && exit 1\nexec %q "$@"\n' "$(command -v mv)" > "$T/fake/mv"
chmod +x "$T/fake/mv"
run deploy "$T/bins/unhealthy"
rm -f -- "${T:?}/fake/mv"
check "hata" test "$RC" -ne 0
check "eski ikilinin kopyası korundu" cmp -s "$TARGET.prev" "$T/bins/old"
check "uyarı" has "eski ikili geri konamadı"

case_ "yeni sürüm sağlıksız"
run deploy "$T/bins/unhealthy"
check "hata" test "$RC" -ne 0
check "eski sürüm geri geldi" running old
check "son loglar" has "FAKE-JOURNAL -u gdrivetools-relay -n 20"
check "yedek yolu" has "$BACKUPS/relay-backup-"
check "logdaki parola gizlendi" hasnt sentinel-generated
check "veritabanı geri yüklenmedi" is "$(cat "$DATA/relay_queue.db")" db
check "artık yok" no_leftovers

wait_remote() {
    [[ -f "$T/remote.pid" ]] || return 1
    local p; p="$(cat "$T/remote.pid")"
    for _ in $(seq 200); do kill -0 -- "-$p" 2>/dev/null || return 0; sleep 0.1; done
    return 1
}
for spec in "HUP good good" "HUP unhealthy old" "TERM good old"; do
    read -r sig bin want <<< "$spec"
    case_ "SSH durdurmadan sonra koptu ($sig, $bin)"
    FAKE_CUT="$sig" run deploy "$T/bins/$bin"
    check "istemci hata verdi" is "$RC" 255
    check "sunucu işi bitirdi" wait_remote
    check "servis $want ile ayakta" running "$want"
    check "artık yok" no_leftovers
done

case_ "bash olmayan giriş kabuğu"
if command -v dash >/dev/null; then
    FAKE_SHELL=dash run deploy "$T/bins/good"
    check "çıkış 0" is "$RC" 0
    check "yeni sürüm çalışıyor" running good
fi

case_ "rollback"
run deploy "$T/bins/good"
run rollback
check "çıkış 0" is "$RC" 0
check "eski sürüm çalışıyor" running old
check "artık yok" no_leftovers

case_ "rollback: yedek yok"
run rollback
check "hata" test "$RC" -ne 0
check "dokunulmadı" untouched
check "artık yok" no_leftovers

case_ "rollback: yedek sağlıksız"
run deploy "$T/bins/good"
newest="$(backups | tail -n 1)"
cp "$T/bins/unhealthy" "${newest:?yedek yok}/gdrivetools-relay"
run rollback
check "hata" test "$RC" -ne 0
check "önceki ikili geri geldi" running good
check "artık yok" no_leftovers

case_ "ayar dosyası yok"
ENVF="$T/yok.env" run help
check "help çalışır" is "$RC" 0
check "rollback yardımda" has rollback
ENVF="$T/yok.env" run deploy "$T/bins/good"
check "deploy reddedilir" test "$RC" -ne 0
check "HOST ister" has RELAY_VPS_HOST
printf 'RELAY_VPS_HOST=203.0.113.10\n' > "$T/nouser.env"
ENVF="$T/nouser.env" run status
check "USER ister" has RELAY_VPS_USER
check "bağlanılmadı" test ! -e "$T/ssh.log"
check "RELAY_VPS_USER için varsayılan yok" grep -qxF 'VPS_USER="${RELAY_VPS_USER:-}"' "$SCRIPT"
check "betikte mutlak proje yolu yok" bash -c '! grep -q "/run/media" "$1"' _ "$SCRIPT"

real_db() { # gerçek preflight'ın okuyabileceği boş veritabanı
    rm -- "${DATA:?}"/relay_queue.db*
    python3 -I -c 'import sqlite3,sys; c=sqlite3.connect(sys.argv[1]); c.executescript("CREATE TABLE relay_jobs(id TEXT, status TEXT, cred_envelope_enc BLOB); CREATE TABLE relay_items(job_id TEXT, status TEXT);"); c.close()' "$DATA/relay_queue.db"
}
case_ "gerçek ikili ile preflight"
if (cd "$REPO" && go build -o "$T/bins/real" ./cmd/gdrivetools-relay); then
    real_db
    run deploy "$T/bins/real"
    check "çıkış 0" is "$RC" 0
    check "preflight çıktısı" has "active_jobs=0"
    check "yeni ikili çalışıyor" running real
    new_server
    real_db
    sed -i 's/^RELAY_API_PASS=.*/RELAY_API_PASS=/' "$R/etc/gdrivetools-relay/relay.env"
    run deploy "$T/bins/real"
    check "gerçek ret: çıkış 3" is "$RC" 3
    check "dokunulmadı" untouched
else
    check "gerçek ikili derlendi" false
fi

# ---------------------------------------------------------------- bump_version.sh
CASE="bump_version.sh"; echo "- $CASE"
B="$T/bump"; mkdir -p "$B/scripts" "$B/cmd/gdrivetools-relay" "$B/frontend"
cp "$REPO/scripts/bump_version.sh" "$B/scripts/"
printf '#!/bin/sh\n: > "%s/stub-build-ran"\n' "$B" > "$B/scripts/build_full_distribution.sh"
cp "$REPO/app.go" "$B/app.go"
cp "$REPO/cmd/gdrivetools-relay/main.go" "$B/cmd/gdrivetools-relay/main.go"
cp "$REPO/frontend/package-lock.json" "$B/frontend/package-lock.json"
OUT="$(cd "$B" && bash scripts/bump_version.sh 8.7.6 2>&1)"; RC=$?
check "çıkış 0" is "$RC" 0
check "derleme taklit edildi" test -e "$B/stub-build-ran"
check "röle sürümü" grep -qx 'const RelayServerVersion = "8.7.6"' "$B/cmd/gdrivetools-relay/main.go"
check "lock: iki satır" is "$(diff "$REPO/frontend/package-lock.json" "$B/frontend/package-lock.json" | grep -c '^>')" 2
check "lock: kök alanlar" is "$(python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["version"], d["packages"][""]["version"])' "$B/frontend/package-lock.json")" "8.7.6 8.7.6"
check "ps1 röle sürümünü günceller" grep -q 'const RelayServerVersion = ' "$REPO/scripts/bump_version.ps1"

if [[ $FAILS -eq 0 ]]; then echo "TÜM TESTLER GEÇTİ"; else echo "$FAILS kontrol başarısız"; fi
[[ $FAILS -eq 0 ]]
