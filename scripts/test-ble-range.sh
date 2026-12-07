#!/usr/bin/env bash
# Script de test de portée Bluetooth (Phase 0 - tesla-ble-link)
# Vérifie l'adaptateur HCI du Raspberry Pi et mesure le RSSI des balises BLE Tesla.
#
# Usage:
#   chmod +x test-ble-range.sh
#   sudo ./test-ble-range.sh [hci0] [duree_sec]

set -euo pipefail

ADAPTER="${1:-hci0}"
DURATION="${2:-30}"

echo "=== 1. Informations adaptateur ($ADAPTER) ==="
if command -v hciconfig >/dev/null 2>&1; then
    hciconfig "$ADAPTER" -a || { echo "Erreur: adaptateur $ADAPTER introuvable."; exit 1; }
else
    echo "hciconfig non disponible (paquet bluez-deprecated)."
fi

echo ""
echo "=== 2. Capacités BlueZ (btmgmt info) ==="
if command -v btmgmt >/dev/null 2>&1; then
    btmgmt --index "${ADAPTER#hci}" info || true
else
    echo "btmgmt non disponible."
fi

echo ""
echo "=== 3. Scan BLE des véhicules Tesla pendant ${DURATION}s ==="
echo "Astuce : les balises Tesla ont un nom du type S<16 hex>C (ex: S1234567890abcdefC)."
echo "Appuie sur Ctrl+C pour arrêter plus tôt."
echo ""

if command -v btmgmt >/dev/null 2>&1; then
    # btmgmt find -l affiche l'adresse MAC, le RSSI et le nom en temps réel
    timeout "${DURATION}" btmgmt --index "${ADAPTER#hci}" find -l 2>/dev/null \
        | grep -E --line-buffered -i "rssi|name S[0-9a-f]{16}C|S[0-9a-f]{16}C" || true
elif command -v bluetoothctl >/dev/null 2>&1; then
    echo "btmgmt absent, repli sur bluetoothctl..."
    bluetoothctl --timeout "$DURATION" scan on
else
    echo "Erreur: ni btmgmt ni bluetoothctl n'est installé (installer le paquet 'bluez')."
    exit 1
fi

echo ""
echo "=== Fin du test ==="
echo "Repères RSSI :"
echo "  > -70 dBm : Excellent (connexion très stable)"
echo "  -70 à -85 dBm : Correct (utilisable)"
echo "  < -85 dBm : Faible (risque de timeouts -> envisager un dongle USB déporté hci1)"
