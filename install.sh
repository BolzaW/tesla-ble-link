#!/usr/bin/env bash
# Installeur autonome pour tesla-ble-link
# Tout est installé exclusivement dans /opt/tesla-ble-link (+ unité systemd).
#
# Installation one-line (dernière release GitHub) :
#   curl -fsSL https://raw.githubusercontent.com/BolzaW/tesla-ble-link/main/install.sh | sudo bash
#
# Installation locale (si le binaire est déjà à côté du script ou dans ./dist/) :
#   sudo ./install.sh
#   sudo ./install.sh --binary ./dist/tesla-ble-link-linux-arm64
#
# Désinstallation propre :
#   sudo ./install.sh --uninstall
#   curl -fsSL https://raw.githubusercontent.com/BolzaW/tesla-ble-link/main/install.sh | sudo bash -s -- --uninstall

set -euo pipefail

REPO="BolzaW/tesla-ble-link"
APP_NAME="tesla-ble-link"
INSTALL_DIR="/opt/${APP_NAME}"
BIN_PATH="${INSTALL_DIR}/${APP_NAME}"
CONF_PATH="${INSTALL_DIR}/${APP_NAME}.toml"
PRIV_KEY_PATH="${INSTALL_DIR}/private.pem"
PUB_KEY_PATH="${INSTALL_DIR}/public.pem"
SERVICE_USER="${APP_NAME}"
SERVICE_FILE="/etc/systemd/system/${APP_NAME}.service"

VERSION="${VERSION:-latest}"
LOCAL_BINARY=""
UNINSTALL=false

log()  { printf '[tesla-ble-link] %s\n' "$*"; }
warn() { printf '[tesla-ble-link] ATTENTION: %s\n' "$*" >&2; }
die()  { printf '[tesla-ble-link] ERREUR: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
    case "$1" in
        --binary)
            [ $# -ge 2 ] || die "--binary attend un chemin de fichier"
            LOCAL_BINARY="$2"
            shift 2
            ;;
        --version)
            [ $# -ge 2 ] || die "--version attend un tag (ex: v1.0.0)"
            VERSION="$2"
            shift 2
            ;;
        --uninstall)
            UNINSTALL=true
            shift
            ;;
        -h|--help)
            sed -n '2,15p' "$0"
            exit 0
            ;;
        *)
            die "Option inconnue : $1"
            ;;
    esac
done

[ "$(id -u)" -eq 0 ] || die "Ce script doit être exécuté en root (utiliser sudo)."

# --- Désinstallation ---
if [ "$UNINSTALL" = true ]; then
    log "Désinstallation de ${APP_NAME}..."
    if command -v systemctl >/dev/null 2>&1; then
        systemctl stop "${APP_NAME}" 2>/dev/null || true
        systemctl disable "${APP_NAME}" 2>/dev/null || true
    fi
    rm -f "${SERVICE_FILE}"
    if command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload || true
    fi
    rm -rf "${INSTALL_DIR}"
    if id "${SERVICE_USER}" >/dev/null 2>&1; then
        userdel "${SERVICE_USER}" 2>/dev/null || true
    fi
    log "Désinstallation terminée (${INSTALL_DIR} et ${SERVICE_FILE} supprimés)."
    exit 0
fi

# --- Détection architecture ---
detect_arch() {
    case "$(uname -m)" in
        aarch64|arm64) echo "arm64" ;;
        armv7l|armv6l) echo "armv7" ;;
        x86_64|amd64)  echo "amd64" ;;
        *) die "Architecture non supportée : $(uname -m)" ;;
    esac
}

ARCH="$(detect_arch)"
ASSET_NAME="${APP_NAME}-linux-${ARCH}"
log "Architecture détectée : ${ARCH} (${ASSET_NAME})"

# --- Résolution source du binaire (local ou GitHub) ---
SCRIPT_DIR=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
    SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi

if [ -z "${LOCAL_BINARY}" ]; then
    for candidate in \
        "./${ASSET_NAME}" \
        "./dist/${ASSET_NAME}" \
        "./${APP_NAME}" \
        "${SCRIPT_DIR:+${SCRIPT_DIR}/${ASSET_NAME}}" \
        "${SCRIPT_DIR:+${SCRIPT_DIR}/dist/${ASSET_NAME}}" \
        "${SCRIPT_DIR:+${SCRIPT_DIR}/${APP_NAME}}"; do
        if [ -n "${candidate}" ] && [ -f "${candidate}" ] && [ -x "${candidate}" ]; then
            LOCAL_BINARY="${candidate}"
            break
        fi
    done
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

SRC_BIN="${TMP_DIR}/${APP_NAME}"
if [ -n "${LOCAL_BINARY}" ]; then
    [ -f "${LOCAL_BINARY}" ] || die "Binaire local introuvable : ${LOCAL_BINARY}"
    log "Utilisation du binaire local : ${LOCAL_BINARY}"
    cp "${LOCAL_BINARY}" "${SRC_BIN}"
else
    command -v curl >/dev/null 2>&1 || die "'curl' est requis pour télécharger depuis GitHub."
    if [ "${VERSION}" = "latest" ]; then
        BASE_URL="https://github.com/${REPO}/releases/latest/download"
    else
        BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
    fi
    log "Téléchargement depuis ${BASE_URL}/${ASSET_NAME}..."
    curl -fsSL "${BASE_URL}/${ASSET_NAME}" -o "${SRC_BIN}" \
        || die "Échec téléchargement de ${BASE_URL}/${ASSET_NAME} (vérifier qu'une release existe ou utiliser --binary)."

    if curl -fsSL "${BASE_URL}/SHA256SUMS" -o "${TMP_DIR}/SHA256SUMS" 2>/dev/null; then
        if command -v sha256sum >/dev/null 2>&1; then
            EXPECTED="$(awk -v f="${ASSET_NAME}" '$2 == f || $2 == "*"f {print $1}' "${TMP_DIR}/SHA256SUMS")"
            if [ -n "${EXPECTED}" ]; then
                ACTUAL="$(sha256sum "${SRC_BIN}" | awk '{print $1}')"
                [ "${EXPECTED}" = "${ACTUAL}" ] || die "Checksum SHA256 invalide (attendu=${EXPECTED}, reçu=${ACTUAL})"
                log "Checksum SHA256 vérifié : OK"
            fi
        fi
    else
        warn "SHA256SUMS introuvable pour cette release, vérification ignorée."
    fi
fi

# --- Création utilisateur système ---
if ! id "${SERVICE_USER}" >/dev/null 2>&1; then
    log "Création de l'utilisateur système '${SERVICE_USER}'..."
    useradd --system --no-create-home --shell /usr/sbin/nologin "${SERVICE_USER}"
fi

# --- Arrêt du service si déjà actif (mise à jour) ---
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet "${APP_NAME}"; then
    log "Arrêt temporaire de ${APP_NAME}.service pour mise à jour..."
    systemctl stop "${APP_NAME}"
fi

# --- Installation dans /opt/tesla-ble-link ---
mkdir -p "${INSTALL_DIR}"
install -m 0755 "${SRC_BIN}" "${BIN_PATH}"

if command -v setcap >/dev/null 2>&1; then
    setcap 'cap_net_raw,cap_net_admin+eip' "${BIN_PATH}"
    log "Capabilities BLE appliquées (cap_net_raw,cap_net_admin+eip)."
else
    warn "'setcap' absent (installer le paquet 'libcap2-bin') — systemd fournira tout de même les capabilities."
fi

# --- Initialisation de la configuration (si absente) ---
NEW_CONFIG=false
if [ ! -f "${CONF_PATH}" ]; then
    NEW_CONFIG=true
    log "Création de la configuration initiale : ${CONF_PATH}"
    cat > "${CONF_PATH}" <<'EOF'
# Configuration tesla-ble-link (/opt/tesla-ble-link/tesla-ble-link.toml)

[general]
log_level = "info"           # debug | info | warn | erro
log_format = "text"          # text | json

[ble]
vin = "LRW3E7FA1MC000000"    # <-- REMPLACER PAR VOTRE VIN (17 caractères)
# Note Raspberry Pi : éviter Wi-Fi 2,4 GHz avec hci0 intégré
# (utiliser Wi-Fi 5 GHz, Ethernet, ou un dongle USB Bluetooth dédié sur hci1).
adapter = "hci0"
private_key_path = "/opt/tesla-ble-link/private.pem"
command_timeout_sec = 10
idle_disconnect_sec = 15

[polling]
vcsec_interval_sec = 60          # Interrogé sans réveiller la voiture
infotainment_interval_sec = 60   # Uniquement si la voiture est éveillée
charging_interval_sec = 20       # Cadence pendant une charge active
away_interval_sec = 120          # Quand le véhicule est hors de portée BLE
wake_on_command = false          # Sécurité : ne réveille que sur commande wake explicite

[mqtt]
broker = "tcp://127.0.0.1:1883"  # <-- REMPLACER PAR L'IP DE VOTRE BROKER MQTT
username = ""
password = ""
base_topic = "tesla-ble-link"
ha_discovery = true
ha_discovery_prefix = "homeassistant"
allow_unlock = false             # Sécurité : autoriser le déverrouillage via MQTT

[http]
enabled = true
listen = "0.0.0.0:8088"
EOF
else
    log "Configuration existante conservée : ${CONF_PATH}"
fi

# --- Génération de la paire de clés (si absente) ---
if [ ! -f "${PRIV_KEY_PATH}" ]; then
    log "Génération de la paire de clés ECDSA P-256..."
    "${BIN_PATH}" keygen -private "${PRIV_KEY_PATH}" -public "${PUB_KEY_PATH}"
else
    log "Clé privée existante conservée : ${PRIV_KEY_PATH}"
fi

# --- Permissions strictes dans /opt/tesla-ble-link ---
chown -R "root:${SERVICE_USER}" "${INSTALL_DIR}"
chmod 0750 "${INSTALL_DIR}"
chmod 0755 "${BIN_PATH}"
chmod 0640 "${CONF_PATH}"
chmod 0640 "${PRIV_KEY_PATH}"
[ -f "${PUB_KEY_PATH}" ] && chmod 0644 "${PUB_KEY_PATH}"

# --- Unité systemd durcie ---
log "Installation du service systemd : ${SERVICE_FILE}"
cat > "${SERVICE_FILE}" <<EOF
[Unit]
Description=tesla-ble-link — Tesla BLE to MQTT/EVCC/HTTP Gateway
Documentation=https://github.com/${REPO}
After=network-online.target bluetooth.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
WorkingDirectory=${INSTALL_DIR}
ExecStart=${BIN_PATH} serve -config ${CONF_PATH}
Restart=on-failure
RestartSec=10s

# Permissions minimales requises pour les sockets HCI bruts (sans root)
AmbientCapabilities=CAP_NET_RAW CAP_NET_ADMIN
CapabilityBoundingSet=CAP_NET_RAW CAP_NET_ADMIN

# Durcissement systemd & compatibilité OverlayFS (aucune écriture disque)
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictNamespaces=true
LockPersonality=true
MemoryDenyWriteExecute=true
ReadOnlyPaths=${INSTALL_DIR}

[Install]
WantedBy=multi-user.target
EOF

if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload
    systemctl enable "${APP_NAME}" >/dev/null
    if [ "${NEW_CONFIG}" = false ] && ! grep -q 'LRW3E7FA1MC000000' "${CONF_PATH}"; then
        log "Démarrage de ${APP_NAME}.service..."
        systemctl start "${APP_NAME}"
    fi
fi

# --- Avertissement préventif Wi-Fi 2,4 GHz sur Raspberry Pi ---
if command -v iw >/dev/null 2>&1; then
    WIFI_FREQ="$(iw dev wlan0 link 2>/dev/null | awk '/freq:/ {print int($2)}' || true)"
    if [ -n "${WIFI_FREQ}" ] && [ "${WIFI_FREQ}" -ge 2400 ] && [ "${WIFI_FREQ}" -le 2500 ]; then
        warn "wlan0 est connecté en Wi-Fi 2,4 GHz (${WIFI_FREQ} MHz). Sur Raspberry Pi, cela perturbe le BLE intégré (hci0) : privilégier Wi-Fi 5 GHz, Ethernet ou un dongle USB (hci1)."
    fi
fi

echo ""
log "Installation terminée dans ${INSTALL_DIR} !"
if [ "${NEW_CONFIG}" = true ] || grep -q 'LRW3E7FA1MC000000' "${CONF_PATH}"; then
    cat <<EOF
Prochaines étapes :
  1. Éditer la configuration (VIN + broker MQTT) :
       sudo nano ${CONF_PATH}
  2. Appairer la clé dans la voiture (carte NFC sur la console centrale) :
       sudo ${BIN_PATH} pair -config ${CONF_PATH} -key ${PUB_KEY_PATH} -timeout 2m
  3. Vérifier l'authentification VCSEC (sans réveiller la voiture) :
       sudo ${BIN_PATH} status -config ${CONF_PATH}
  4. Démarrer le service et suivre les logs :
       sudo systemctl start ${APP_NAME}
       sudo journalctl -u ${APP_NAME} -f
EOF
else
    log "Service actif ! Voir les logs : sudo journalctl -u ${APP_NAME} -f"
fi
