#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# GDriveTools Bulut Röle Sunucusu (gdrivetools-relay) — Linux VPS Kurulum Betiği
#
# Bu betik:
#   1. Loopback (127.0.0.1:15572) üzerinde yalnızca yerelden erişilen `rclone rcd`
#      servisini (`gdrivetools-rclone.service`) kurar. (Mevcut 5572 ile çakışmaz.)
#   2. `gdrivetools-relay` ikilisini `/usr/local/bin/gdrivetools-relay` konumuna kurar.
#   3. İstenirse self-signed CA + sunucu TLS sertifikası (SAN: IP/DNS) üretir.
#   4. `RELAY_MASTER_KEY`, API Bearer token, loopback Rclone parolası ve ilk
#      Supervisor parolasını üretip `/etc/gdrivetools-relay/relay.env` (0600) yazar.
#   5. `gdrivetools-relay.service` systemd birimini etkinleştirip başlatır.
#   6. GDriveTools Ayarlar -> Bulut Aktarım sekmesine yapıştırılacak özeti ekrana yazar.
#
# Kullanım:
#   sudo bash install_relay_server.sh [SEÇENEKLER]
#
# Seçenekler:
#   --binary PATH          Derlenmiş gdrivetools-relay ikilisi (varsayılan: ./gdrivetools-relay)
#   --public-host HOST     İstemcilerin bağlanacağı IP veya domain (ör. 35.196.74.16 veya relay.ornek.com)
#   --port PORT            HTTPS dinleme portu (varsayılan: 8443)
#   --rclone-port PORT     Loopback rclone rcd portu (varsayılan: 15572)
#   --max-concurrent N     Global eşzamanlı transfer limiti (varsayılan: 2; e2-micro için önerilen)
#   --max-per-host N       Aynı FTP/SFTP sunucusu başına limit (varsayılan: 2)
#   --supervisor-pass STR  İlk kurulum Supervisor parolası (boşsa rastgele üretilir)
#   --no-tls               TLS kapalı, yalnızca 127.0.0.1 (Caddy/Nginx reverse proxy arkası için)
# ==============================================================================

BIN_SRC="./gdrivetools-relay"
PUBLIC_HOST=""
PORT="8443"
RCLONE_PORT="15572"
MAX_CONCURRENT="2"
MAX_PER_HOST="2"
SUPERVISOR_INIT_PASS=""
NO_TLS=0

while [[ $# -gt 0 ]]; do
    case "$1" in
        --binary) BIN_SRC="$2"; shift 2 ;;
        --public-host) PUBLIC_HOST="$2"; shift 2 ;;
        --port) PORT="$2"; shift 2 ;;
        --rclone-port) RCLONE_PORT="$2"; shift 2 ;;
        --max-concurrent) MAX_CONCURRENT="$2"; shift 2 ;;
        --max-per-host) MAX_PER_HOST="$2"; shift 2 ;;
        --supervisor-pass) SUPERVISOR_INIT_PASS="$2"; shift 2 ;;
        --no-tls) NO_TLS=1; shift ;;
        -h|--help)
            sed -n '4,28p' "$0"
            exit 0
            ;;
        *)
            echo "Hata: Bilinmeyen parametre: $1" >&2
            exit 2
            ;;
    esac
done

if [[ $EUID -ne 0 ]]; then
    echo "Hata: Bu betik sudo/root yetkisiyle çalıştırılmalıdır." >&2
    exit 1
fi

if [[ ! -f "$BIN_SRC" ]]; then
    echo "Hata: gdrivetools-relay ikilisi bulunamadı: $BIN_SRC" >&2
    echo "Önce Linux üzerinde derleyip --binary ile yolunu verin." >&2
    exit 1
fi

if ! command -v rclone >/dev/null 2>&1; then
    echo "Hata: rclone kurulu değil. Kurmak için: curl https://rclone.org/install.sh | sudo bash" >&2
    exit 1
fi

if ! command -v openssl >/dev/null 2>&1; then
    echo "Hata: openssl kurulu değil (sudo apt install -y openssl)." >&2
    exit 1
fi

if [[ -z "$PUBLIC_HOST" ]]; then
    PUBLIC_HOST="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
    if [[ -z "$PUBLIC_HOST" ]]; then
        PUBLIC_HOST="127.0.0.1"
    fi
fi

SERVICE_USER="gdrivetools-relay"
ETC_DIR="/etc/gdrivetools-relay"
DATA_DIR="/var/lib/gdrivetools-relay"
CERT_DIR="$ETC_DIR/certs"
ENV_FILE="$ETC_DIR/relay.env"

if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
    useradd --system --home "$DATA_DIR" --shell /usr/sbin/nologin "$SERVICE_USER"
fi

mkdir -p "$ETC_DIR" "$DATA_DIR" "$CERT_DIR"
chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR"
chown "root:$SERVICE_USER" "$ETC_DIR" "$CERT_DIR"
chmod 700 "$DATA_DIR"
chmod 750 "$ETC_DIR" "$CERT_DIR"

install -m 755 "$BIN_SRC" /usr/local/bin/gdrivetools-relay

# Mevcut env dosyası varsa anahtarları koru; yoksa güvenli rastgele değerler üret.
if [[ -f "$ENV_FILE" ]]; then
    echo "Bilgi: Mevcut $ENV_FILE korunuyor."
    # shellcheck disable=SC1090
    source "$ENV_FILE"
else
    RELAY_MASTER_KEY="$(openssl rand -hex 32)"
    RELAY_API_USER="relay"
    RELAY_API_PASS="$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-24)"
    RELAY_RCLONE_USER="rc_local"
    RELAY_RCLONE_PASS="$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-24)"
    if [[ -z "$SUPERVISOR_INIT_PASS" ]]; then
        SUPERVISOR_INIT_PASS="$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-20)"
    fi
fi

LISTEN_ADDR="0.0.0.0:${PORT}"
TLS_CERT_PATH=""
TLS_KEY_PATH=""
CA_BASE64=""
ENDPOINT_URL="https://${PUBLIC_HOST}:${PORT}"

if [[ $NO_TLS -eq 1 ]]; then
    LISTEN_ADDR="127.0.0.1:${PORT}"
    ENDPOINT_URL="http://127.0.0.1:${PORT}"
else
    if [[ ! -f "$CERT_DIR/ca.pem" || ! -f "$CERT_DIR/server.pem" || ! -f "$CERT_DIR/server.key" ]]; then
        echo "TLS CA ve sunucu sertifikası üretiliyor (HOST=$PUBLIC_HOST)..."
        openssl genrsa -out "$CERT_DIR/ca.key" 4096 2>/dev/null
        openssl req -x509 -new -nodes -key "$CERT_DIR/ca.key" -sha256 -days 3650 \
            -subj "/CN=GDriveTools Relay Root CA" -out "$CERT_DIR/ca.pem" 2>/dev/null

        openssl genrsa -out "$CERT_DIR/server.key" 2048 2>/dev/null
        openssl req -new -key "$CERT_DIR/server.key" \
            -subj "/CN=${PUBLIC_HOST}" -out "$CERT_DIR/server.csr" 2>/dev/null

        SAN_LINE="DNS:${PUBLIC_HOST},IP:127.0.0.1"
        if [[ "$PUBLIC_HOST" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
            SAN_LINE="IP:${PUBLIC_HOST},IP:127.0.0.1"
        fi
        cat > "$CERT_DIR/ext.cnf" <<EOF
basicConstraints=CA:FALSE
keyUsage=digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=${SAN_LINE}
EOF
        openssl x509 -req -in "$CERT_DIR/server.csr" -CA "$CERT_DIR/ca.pem" -CAkey "$CERT_DIR/ca.key" \
            -CAcreateserial -out "$CERT_DIR/server.pem" -days 825 -sha256 -extfile "$CERT_DIR/ext.cnf" 2>/dev/null
        rm -f "$CERT_DIR/server.csr" "$CERT_DIR/ext.cnf"
        chown "$SERVICE_USER:$SERVICE_USER" "$CERT_DIR/server.pem" "$CERT_DIR/server.key" "$CERT_DIR/ca.pem"
        chmod 600 "$CERT_DIR/ca.key" "$CERT_DIR/server.key"
        chmod 644 "$CERT_DIR/ca.pem" "$CERT_DIR/server.pem"
    fi
    TLS_CERT_PATH="$CERT_DIR/server.pem"
    TLS_KEY_PATH="$CERT_DIR/server.key"
    CA_BASE64="$(base64 -w 0 "$CERT_DIR/ca.pem")"
fi

if [[ ! -f "$ENV_FILE" ]]; then
    cat > "$ENV_FILE" <<EOF
RELAY_LISTEN=${LISTEN_ADDR}
RELAY_DATA_DIR=${DATA_DIR}
RELAY_TLS_CERT=${TLS_CERT_PATH}
RELAY_TLS_KEY=${TLS_KEY_PATH}
RELAY_API_USER=${RELAY_API_USER}
RELAY_API_PASS=${RELAY_API_PASS}
RELAY_RCLONE_URL=http://127.0.0.1:${RCLONE_PORT}
RELAY_RCLONE_USER=${RELAY_RCLONE_USER}
RELAY_RCLONE_PASS=${RELAY_RCLONE_PASS}
RELAY_MASTER_KEY=${RELAY_MASTER_KEY}
RELAY_SUPERVISOR_INIT_PASSWORD=${SUPERVISOR_INIT_PASS}
RELAY_MAX_CONCURRENT=${MAX_CONCURRENT}
RELAY_MAX_PER_HOST=${MAX_PER_HOST}
EOF
    chown "$SERVICE_USER:$SERVICE_USER" "$ENV_FILE"
    chmod 600 "$ENV_FILE"
fi

RCLONE_BIN="$(command -v rclone)"

cat > /etc/systemd/system/gdrivetools-rclone.service <<EOF
[Unit]
Description=GDriveTools Loopback Rclone RC Daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
EnvironmentFile=${ENV_FILE}
ExecStart=${RCLONE_BIN} rcd --rc-addr=127.0.0.1:${RCLONE_PORT} --rc-user=\${RELAY_RCLONE_USER} --rc-pass=\${RELAY_RCLONE_PASS} --rc-no-auth=false --rc-enable-metrics=false --config=/dev/null --use-mmap
Restart=always
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

cat > /etc/systemd/system/gdrivetools-relay.service <<EOF
[Unit]
Description=GDriveTools 24/7 Cloud Relay Orchestrator
After=network-online.target gdrivetools-rclone.service
Requires=gdrivetools-rclone.service

[Service]
Type=simple
User=${SERVICE_USER}
EnvironmentFile=${ENV_FILE}
ExecStart=/usr/local/bin/gdrivetools-relay run
Restart=always
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now gdrivetools-rclone.service
sleep 1
systemctl enable --now gdrivetools-relay.service

echo ""
echo "====================================================================="
echo "🎉 gdrivetools-relay kuruldu ve başlatıldı!"
echo "====================================================================="
echo "Ayarlar -> Bulut Aktarım (GDriveTools Bulut Röle Sunucusu):"
echo "  Endpoint URL        : ${ENDPOINT_URL}"
echo "  Kullanıcı Adı       : ${RELAY_API_USER}"
echo "  Parola              : ${RELAY_API_PASS}"
echo "  Supervisor Parolası : ${SUPERVISOR_INIT_PASS:-'(mevcut relay.env korundu)'}"
echo "  Max Concurrent      : ${MAX_CONCURRENT} (host başına: ${MAX_PER_HOST})"
if [[ -n "$CA_BASE64" ]]; then
    echo "  CA Sertifikası (Base64):"
    echo "${CA_BASE64}"
fi
echo ""
echo "Durum kontrol: systemctl status gdrivetools-rclone gdrivetools-relay"
echo "Parola sıfırla: sudo -u ${SERVICE_USER} /usr/local/bin/gdrivetools-relay reset-supervisor-password --data-dir ${DATA_DIR}"
echo "Firewall (ufw/GCP): sadece ${PORT}/tcp açın (${RCLONE_PORT} loopback portunu ASLA dışarı açmayın; geçiş tamamlanınca eski 5572 servisini ve 5572 kuralını kapatabilirsiniz)"
echo "====================================================================="
