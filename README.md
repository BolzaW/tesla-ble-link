# `tesla-ble-link`

Passerelle Linux autonome écrite en **Go pur (`CGO_ENABLED=0`)** reliant un véhicule **Tesla en Bluetooth Low Energy (BLE)** à **MQTT (Home Assistant Auto-Discovery)**, **EVCC** et une **API HTTP légère** — compilée en un unique binaire natif sans Docker ni dépendances externes.

---

## Caractéristiques clés

- **SDK officiel Tesla :** Importation directe de `github.com/teslamotors/vehicle-command` (ECDH P-256, AES-GCM, Protobuf, sockets HCI bruts Linux) — zéro appel CLI externe.
- **Respect strict de la veille véhicule (leçons d'`esphome-tesla-ble`) :**
  - Séparation stricte **VCSEC** (interrogé sans réveiller la voiture) vs **Infotainment** (interrogé uniquement si `Awake` ou `Charging`, règle **`NO_WAKE_SKIP`**).
  - Un véhicule **déverrouillé au garage** reste en état `Asleep` tant que VCSEC indique la veille.
  - Libération automatique de la connexion BLE après `idle_disconnect_sec` pour ne jamais bloquer la limite des **3 connexions BLE simultanées** de la Tesla.
  - File de commandes sérialisée avec **déduplication** (`set_amps`, `set_limit`) et **backoff exponentiel anti-lockout** (`5s → 15s → 45s → 120s`).
- **Home Assistant & EVCC prêts à l'emploi :** 19 entités MQTT Auto-Discovery (capteurs, binary sensors, switches, lock, numbers, buttons), garde de sécurité `allow_unlock = false` par défaut, et endpoints HTTP `/health` & `/status` (cache mémoire uniquement).
- **Stateless & OverlayFS-ready :** Aucune écriture disque en fonctionnement nominal, unité `systemd` durcie sans `root` (`CAP_NET_RAW`, `CAP_NET_ADMIN`).

---

## Prérequis matériel important (Raspberry Pi)

> [!IMPORTANT]
> Sur Raspberry Pi (3B, 3B+, 4, Zero W / Zero 2 W), **le Wi-Fi 2,4 GHz partage la même puce radio que le Bluetooth intégré `hci0`**, ce qui empêche la réception des trames `SCAN_RSP` et fait couper les connexions GATT.
> Utilisez **Wi-Fi 5 GHz**, **Ethernet**, ou un **dongle USB Bluetooth dédié (`hci1`)**. Voir [docs/PHASE0_REPORT.md](docs/PHASE0_REPORT.md) et [docs/OVERLAYFS_RASPBERRY_PI.md](docs/OVERLAYFS_RASPBERRY_PI.md).

---

## Installation rapide (one-liner)

Tout est installé proprement dans **`/opt/tesla-ble-link`** (binaire, configuration, clés) + l'unité `systemd` `/etc/systemd/system/tesla-ble-link.service` :

```bash
# Depuis GitHub Releases (détection automatique arm64/armv7/amd64 + SHA256)
curl -fsSL https://raw.githubusercontent.com/BolzaW/tesla-ble-link/main/install.sh | sudo bash

# Ou en local si le binaire est déjà à côté du script (ou dans ./dist/)
sudo ./install.sh

# Désinstallation complète
curl -fsSL https://raw.githubusercontent.com/BolzaW/tesla-ble-link/main/install.sh | sudo bash -s -- --uninstall
```

Ensuite, éditez `/opt/tesla-ble-link/tesla-ble-link.toml`, appairez votre clé et démarrez le service :

```bash
sudo nano /opt/tesla-ble-link/tesla-ble-link.toml
sudo /opt/tesla-ble-link/tesla-ble-link pair -config /opt/tesla-ble-link/tesla-ble-link.toml -key /opt/tesla-ble-link/public.pem -timeout 2m
sudo /opt/tesla-ble-link/tesla-ble-link status -config /opt/tesla-ble-link/tesla-ble-link.toml
sudo systemctl start tesla-ble-link
```

---

## Topics MQTT

| Topic | Sens | Description |
| :--- | :--- | :--- |
| `<base>/<vin>/availability` | Pub | `online` / `offline` (LWT, retained) |
| `<base>/<vin>/state/vcsec` | Pub | JSON (`state`, `presence`, `asleep`, `locked`, `charge_port_open`, `rssi`, `updated_at`) |
| `<base>/<vin>/state/charge` | Pub | JSON (`soc`, `charging_state`, `is_charging`, `charge_amps`, `charge_limit_soc`, `charger_power_kw`, ...) |
| `<base>/<vin>/command/<action>` | Sub | `wake`, `lock`, `unlock`, `charge`, `charge_start`, `charge_stop`, `set_amps`, `set_limit`, `charge_port_open`, `climate`, `force_poll` |

---

## Documentation

- [Guide d'appairage BLE (NFC)](docs/PAIRING_GUIDE.md)
- [Déploiement Raspberry Pi & OverlayFS](docs/OVERLAYFS_RASPBERRY_PI.md)
- [Intégration EVCC (MQTT & HTTP)](docs/EVCC_INTEGRATION.md)
- [Bilan matériel Phase 0 (BLE vs Wi-Fi 2,4 GHz)](docs/PHASE0_REPORT.md)
- [Exemple de configuration TOML](deploy/tesla-ble-link.toml.example)

---

## Compilation & Tests (Linux / WSL)

```bash
make vet
make test
make build-all   # Génère dist/tesla-ble-link-linux-{arm64,armv7,amd64} + SHA256SUMS
```

## Licence

Ce projet est distribué sous licence [MIT](LICENSE).
Voir [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) pour la liste des bibliothèques tierces embarquées et les remerciements (dont l'inspiration issue de [PedroKTFC/esphome-tesla-ble](https://github.com/PedroKTFC/esphome-tesla-ble) sur la gestion de la veille BLE).
