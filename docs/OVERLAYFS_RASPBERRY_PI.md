# Déploiement Raspberry Pi & Mode OverlayFS (`tesla-ble-link`)

`tesla-ble-link` est conçu pour fonctionner sur un **Raspberry Pi en lecture seule (OverlayFS)**, avec une empreinte mémoire réduite (~15–30 Mo RAM), sans Docker et sans écriture disque en fonctionnement nominal.

---

## 1. Prérequis matériel critique : Wi-Fi 2,4 GHz vs BLE

Sur les Raspberry Pi équipés d'une puce combo Wi-Fi + Bluetooth (Pi 3B, 3B+, 4, Zero W / Zero 2 W), **le Wi-Fi 2,4 GHz et le BLE partagent la même radio et la même antenne 2,4 GHz**. En pratique (validé en [Phase 0](PHASE0_REPORT.md)), un Pi connecté en Wi-Fi 2,4 GHz perd les trames `SCAN_RSP` et coupe les connexions GATT.

Choisissez **obligatoirement** l'une des trois options suivantes :

| Option | Modèles compatibles | Recommandation |
| :--- | :--- | :--- |
| **Wi-Fi 5 GHz** | Pi 3B+, 3A+, 4, 400, 5, CM4/CM5 | Solution la plus simple si le 5 GHz porte jusqu'au garage. |
| **Ethernet filaire** | Pi 3B, 3B+, 4, 5 | Désactiver `wlan0` (`dtoverlay=disable-wifi`). |
| **Dongle USB Bluetooth (`hci1`)** | **Tous** (indispensable sur **Pi 3B** et **Pi Zero 2 W** en Wi-Fi) | Permet aussi de déporter le dongle hors d'un boîtier via une rallonge USB. |

*(Avec un dongle USB Bluetooth, vous pouvez soit configurer `adapter = "hci1"` dans `tesla-ble-link.toml`, soit désactiver le Bluetooth intégré avec `dtoverlay=disable-bt` dans `/boot/firmware/config.txt` pour que le dongle devienne `hci0`.)*

---

## 2. Installation automatique (recommandée)

Le script [install.sh](../install.sh) installe **tout dans `/opt/tesla-ble-link`** (binaire, configuration, clés) + l'unité `systemd`, configure l'utilisateur système `tesla-ble-link` et applique `setcap` :

```bash
curl -fsSL https://raw.githubusercontent.com/BolzaW/tesla-ble-link/main/install.sh | sudo bash
```

*(Pour désinstaller proprement : `curl -fsSL https://raw.githubusercontent.com/BolzaW/tesla-ble-link/main/install.sh | sudo bash -s -- --uninstall`.)*

---

## 3. Installation manuelle (référence)

1. Créez l'utilisateur système dédié et le répertoire unique `/opt/tesla-ble-link` :
   ```bash
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin tesla-ble-link
   sudo mkdir -p /opt/tesla-ble-link
   sudo install -m 0755 tesla-ble-link-linux-arm64 /opt/tesla-ble-link/tesla-ble-link
   sudo setcap 'cap_net_raw,cap_net_admin+eip' /opt/tesla-ble-link/tesla-ble-link
   ```
2. Copiez la configuration et générez les clés (voir [PAIRING_GUIDE.md](PAIRING_GUIDE.md)), puis verrouillez les permissions :
   ```bash
   sudo cp deploy/tesla-ble-link.toml.example /opt/tesla-ble-link/tesla-ble-link.toml
   sudo nano /opt/tesla-ble-link/tesla-ble-link.toml
   sudo chown -R root:tesla-ble-link /opt/tesla-ble-link
   sudo chmod 0750 /opt/tesla-ble-link
   sudo chmod 0640 /opt/tesla-ble-link/tesla-ble-link.toml /opt/tesla-ble-link/private.pem
   ```
   *(En fonctionnement nominal, `tesla-ble-link` ne fait **aucune écriture** dans `/opt/tesla-ble-link` : il est 100 % compatible avec `ReadOnlyPaths=/opt/tesla-ble-link` et OverlayFS.)*

---

## 4. Service `systemd` durci

Installez et activez l'unité fournie dans [deploy/systemd/tesla-ble-link.service](../deploy/systemd/tesla-ble-link.service) :

```bash
sudo cp deploy/systemd/tesla-ble-link.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now tesla-ble-link
sudo journalctl -u tesla-ble-link -f
```

---

## 5. Optimisations Raspberry Pi recommandées

- **Désactiver la mise en veille USB** (si dongle USB `hci1`) : ajoutez `usbcore.autosuspend=-1` dans `/boot/firmware/cmdline.txt`.
- **Activer OverlayFS** une fois la configuration et l'appairage validés :
  ```bash
  sudo raspi-config nonint do_overlayfs 0
  sudo reboot
  ```
- **Validation 24h :** Surveillez les logs (`journalctl -u tesla-ble-link`) pendant 24h avec la voiture garée (verrouillée puis déverrouillée) pour confirmer **0 réveil intempestif** (`NO_WAKE_SKIP` actif).
