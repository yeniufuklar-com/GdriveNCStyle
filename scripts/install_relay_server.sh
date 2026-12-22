#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# GDriveTools Cloud Relay Server (gdrivetools-relay) — Linux VPS Installer
#
# This script:
#   1. Installs a loopback-only `rclone rcd` daemon (`gdrivetools-rclone.service`)
#      bound to 127.0.0.1:<RCLONE_PORT> (default: 15572).
#   2. Installs the `gdrivetools-relay` binary to `/usr/local/bin/gdrivetools-relay`.
#   3. Optionally generates a self-signed CA + server TLS certificate (SAN: IP/DNS).
#   4. Generates `RELAY_MASTER_KEY`, API password, loopback Rclone password, and initial
#      Supervisor password (or uses values from your env file / CLI) and writes them
#      to `/etc/gdrivetools-relay/relay.env` (0600).
#   5. Enables and starts `gdrivetools-relay.service`.
#   6. Prints the connection summary to paste into GDriveTools Settings -> Cloud Relay.
#
# Usage:
#   sudo bash install_relay_server.sh [OPTIONS]
#
# Configuration File:
#   Copy `relay_install.env.example` to `relay_install.local.env` in the same folder
#   as this script (it is loaded automatically and ignored by git), or pass --env-file.
#   Precedence: CLI flags > env file > built-in defaults.
#
# Note:
#   --supervisor-pass and --admin-pass seed the first-install passwords only. Once a
#   password hash exists, use the installed binary's reset-*-password subcommands with
#   --data-dir /var/lib/gdrivetools-relay (or the RELAY_DATA_DIR from relay.env).
#
# Options:
#   --env-file PATH        Path to a KEY=VALUE env file (default: ./relay_install.local.env)
#   --binary PATH          Compiled gdrivetools-relay binary (default: ./gdrivetools-relay)
#   --public-host HOST     Client-facing IP or domain (e.g., 203.0.113.10 or relay.example.com)
#   --port PORT            HTTPS listen port (default: 8443)
#   --rclone-port PORT     Loopback rclone rcd port (default: 15572)
#   --max-concurrent N     Global concurrent transfer limit (default: 2; recommended for e2-micro)
#   --max-per-host N       Concurrent limit per FTP/SFTP host (default: 2)
#   --api-user USER        API username (default: relay)
#   --api-pass STR         API password (auto-generated if empty)
#   --supervisor-pass STR  Initial Supervisor password (auto-generated if empty)
#   --admin-pass STR       Initial Admin password (auto-generated if empty)
#   --no-tls               Disable TLS and bind to 127.0.0.1 only (behind Caddy/Nginx)
#   -h, --help             Show this help message
# ==============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Built-in defaults
BIN_SRC="./gdrivetools-relay"
PUBLIC_HOST=""
PORT="8443"
RCLONE_PORT="15572"
MAX_CONCURRENT="2"
MAX_PER_HOST="2"
RELAY_API_USER="relay"
RELAY_API_PASS=""
SUPERVISOR_INIT_PASS=""
ADMIN_INIT_PASS=""
NO_TLS=0
ENV_CONFIG_FILE=""
ENV_CONFIG_EXPLICIT=0

# Safe KEY=VALUE env loader (no shell execution / no `source`).
load_env_file() {
    local file="$1"
    if [[ ! -f "$file" ]]; then
        echo "Error: Env file not found: $file" >&2
        exit 1
    fi
    echo "Loading configuration from: $file"
    local line key val
    while IFS= read -r line || [[ -n "$line" ]]; do
        # Strip trailing CR (CRLF tolerance)
        line="${line%$'\r'}"
        # Skip empty lines and comments
        [[ "$line" =~ ^[[:space:]]*$ ]] && continue
        [[ "$line" =~ ^[[:space:]]*# ]] && continue
        if [[ "$line" != *"="* ]]; then
            continue
        fi
        key="${line%%=*}"
        val="${line#*=}"
        # Trim whitespace around key and leading/trailing spaces on value
        key="$(echo "$key" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
        val="$(echo "$val" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
        # Strip matching surrounding single or double quotes
        if [[ ${#val} -ge 2 ]]; then
            if [[ "${val:0:1}" == '"' && "${val: -1}" == '"' ]]; then
                val="${val:1:${#val}-2}"
            elif [[ "${val:0:1}" == "'" && "${val: -1}" == "'" ]]; then
                val="${val:1:${#val}-2}"
            fi
        fi
        case "$key" in
            BIN_SRC) BIN_SRC="$val" ;;
            PUBLIC_HOST) PUBLIC_HOST="$val" ;;
            PORT) PORT="$val" ;;
            RCLONE_PORT) RCLONE_PORT="$val" ;;
            MAX_CONCURRENT) MAX_CONCURRENT="$val" ;;
            MAX_PER_HOST) MAX_PER_HOST="$val" ;;
            RELAY_API_USER) [[ -n "$val" ]] && RELAY_API_USER="$val" ;;
            RELAY_API_PASS) RELAY_API_PASS="$val" ;;
            SUPERVISOR_INIT_PASS) SUPERVISOR_INIT_PASS="$val" ;;
            ADMIN_INIT_PASS) ADMIN_INIT_PASS="$val" ;;
            NO_TLS)
                if [[ "$val" == "1" || "$val" == "true" || "$val" == "yes" ]]; then
                    NO_TLS=1
                else
                    NO_TLS=0
                fi
                ;;
            *)
                echo "Warning: Ignoring unknown key in $file: $key" >&2
                ;;
        esac
    done < "$file"
}

# Pass 1: detect --help and --env-file so env values are loaded before CLI overrides.
ORIG_ARGS=("$@")
while [[ $# -gt 0 ]]; do
    case "$1" in
        --env-file)
            ENV_CONFIG_FILE="$2"
            ENV_CONFIG_EXPLICIT=1
            shift 2
            ;;
        -h|--help)
            sed -n '4,45p' "$0"
            exit 0
            ;;
        --binary|--public-host|--port|--rclone-port|--max-concurrent|--max-per-host|--api-user|--api-pass|--supervisor-pass|--admin-pass)
            shift 2
            ;;
        --no-tls)
            shift
            ;;
        *)
            echo "Error: Unknown option: $1" >&2
            exit 2
            ;;
    esac
done

if [[ $ENV_CONFIG_EXPLICIT -eq 1 ]]; then
    load_env_file "$ENV_CONFIG_FILE"
elif [[ -f "$SCRIPT_DIR/relay_install.local.env" ]]; then
    load_env_file "$SCRIPT_DIR/relay_install.local.env"
fi

# Pass 2: apply CLI flags (override env file and defaults).
set -- "${ORIG_ARGS[@]}"
while [[ $# -gt 0 ]]; do
    case "$1" in
        --env-file) shift 2 ;;
        --binary) BIN_SRC="$2"; shift 2 ;;
        --public-host) PUBLIC_HOST="$2"; shift 2 ;;
        --port) PORT="$2"; shift 2 ;;
        --rclone-port) RCLONE_PORT="$2"; shift 2 ;;
        --max-concurrent) MAX_CONCURRENT="$2"; shift 2 ;;
        --max-per-host) MAX_PER_HOST="$2"; shift 2 ;;
        --api-user) RELAY_API_USER="$2"; shift 2 ;;
        --api-pass) RELAY_API_PASS="$2"; shift 2 ;;
        --supervisor-pass) SUPERVISOR_INIT_PASS="$2"; shift 2 ;;
        --admin-pass) ADMIN_INIT_PASS="$2"; shift 2 ;;
        --no-tls) NO_TLS=1; shift ;;
        *)
            echo "Error: Unknown option: $1" >&2
            exit 2
            ;;
    esac
done

if [[ $EUID -ne 0 ]]; then
    echo "Error: This script must be run with sudo/root privileges." >&2
    exit 1
fi

if [[ ! -f "$BIN_SRC" ]]; then
    echo "Error: gdrivetools-relay binary not found: $BIN_SRC" >&2
    echo "Build it for Linux first and pass its path via --binary or BIN_SRC in your env file." >&2
    exit 1
fi

if ! command -v rclone >/dev/null 2>&1; then
    echo "Error: rclone is not installed. Install it via: curl https://rclone.org/install.sh | sudo bash" >&2
    exit 1
fi

if ! command -v openssl >/dev/null 2>&1; then
    echo "Error: openssl is not installed (run: sudo apt install -y openssl)." >&2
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

# Preserve existing secrets on re-runs; otherwise use env values or generate random ones.
if [[ -f "$ENV_FILE" ]]; then
    echo "Info: Preserving existing $ENV_FILE."
    # shellcheck disable=SC1090
    source "$ENV_FILE"
else
    RELAY_MASTER_KEY="$(openssl rand -hex 32)"
    if [[ -z "$RELAY_API_USER" ]]; then
        RELAY_API_USER="relay"
    fi
    if [[ -z "$RELAY_API_PASS" ]]; then
        RELAY_API_PASS="$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-24)"
    fi
    RELAY_RCLONE_USER="rc_local"
    RELAY_RCLONE_PASS="$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-24)"
    if [[ -z "$SUPERVISOR_INIT_PASS" ]]; then
        SUPERVISOR_INIT_PASS="$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-20)"
    fi
    if [[ -z "$ADMIN_INIT_PASS" ]]; then
        ADMIN_INIT_PASS="$(openssl rand -base64 18 | tr -d '/+=' | cut -c1-20)"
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
        echo "Generating TLS CA and server certificate (HOST=$PUBLIC_HOST)..."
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
RELAY_ADMIN_INIT_PASSWORD=${ADMIN_INIT_PASS}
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
ExecStart=${RCLONE_BIN} rcd --rc-addr=127.0.0.1:${RCLONE_PORT} --rc-user=\${RELAY_RCLONE_USER} --rc-pass=\${RELAY_RCLONE_PASS} --rc-no-auth=false --rc-enable-metrics=false --config=/dev/null --use-mmap --max-stats-groups=100000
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
echo "gdrivetools-relay has been installed and started!"
echo "====================================================================="
echo "GDriveTools Settings -> Cloud Relay (GDriveTools Cloud Relay Server):"
echo "  Endpoint URL        : ${ENDPOINT_URL}"
echo "  Username            : ${RELAY_API_USER}"
echo "  Password            : ${RELAY_API_PASS}"
echo "  Supervisor Password : ${SUPERVISOR_INIT_PASS:-'(preserved from existing relay.env)'}"
echo "  Admin Password      : ${ADMIN_INIT_PASS:-'(preserved / use: gdrivetools-relay reset-admin-password)'}"
echo "  Max Concurrent      : ${MAX_CONCURRENT} (per host: ${MAX_PER_HOST})"
if [[ -n "$CA_BASE64" ]]; then
    echo "  CA Certificate (Base64):"
    echo "${CA_BASE64}"
fi
echo ""
echo "Status check    : systemctl status gdrivetools-rclone gdrivetools-relay"
echo "Reset supervisor: sudo -u ${SERVICE_USER} /usr/local/bin/gdrivetools-relay reset-supervisor-password --data-dir ${DATA_DIR}"
echo "Reset admin     : sudo -u ${SERVICE_USER} /usr/local/bin/gdrivetools-relay reset-admin-password --data-dir ${DATA_DIR}"
echo "Password note   : --supervisor-pass/--admin-pass are initial-only; use the reset commands for existing installs."
echo "Firewall note   : open only ${PORT}/tcp (NEVER expose loopback port ${RCLONE_PORT}/tcp publicly)"
echo "====================================================================="
