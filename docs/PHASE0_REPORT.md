# Bilan de la Phase 0 — Validation matérielle & BLE (`tesla-ble-link`)

## 1. Environnement de test
- **Hôte :** Raspberry Pi 3 Model B Plus Rev 1.3 (`hci0` intégré, contrôleur Cypress Semiconductor, Bluetooth 5.0).
- **Outil de mesure :** [cmd/ble-probe/main.go](../cmd/ble-probe/main.go) compilé en Go (`CGO_ENABLED=0`) avec `github.com/teslamotors/vehicle-command v0.4.1`.
- **Cible :** Véhicule Tesla identifié par sa balise BLE dérivée du VIN (`S<hash16>C`).

---

## 2. Résultats comparatifs : Wi-Fi 2,4 GHz vs Wi-Fi 5 GHz

| Condition | Réception balise (`S...C`) | RSSI observé | Connexion GATT + MTU |
| :--- | :--- | :--- | :--- |
| **Wi-Fi 2,4 GHz** (2457 MHz)<br>*Véhicule stationné dehors devant le garage* | **Échec** (`0` `SCAN_RSP` reçu sous `go-ble`, timeouts répétés) | `-59` à `-72 dBm` (trames `ADV_IND` brutes) | **Échec** (`go-ble` : `input channel closed` ; BlueZ : `le-connection-abort-by-local`) |
| **Wi-Fi 5 GHz** (5500 MHz)<br>*Véhicule dans le garage (< 1 m)* | **100 % succès** (`16/16` paquets en mode natif `-vc-scan`, 9–179 ms) | `-49` / `-44,8` / `-43 dBm` | **Succès en 621 ms** |

---

## 3. Enseignement majeur : le conflit Wi-Fi 2,4 GHz / Bluetooth sur Raspberry Pi

- Sur les Raspberry Pi équipés d'une puce combo Wi-Fi + Bluetooth (Pi 3B, 3B+, 4, Zero W / Zero 2 W), **le Wi-Fi 2,4 GHz et le BLE partagent la même radio et la même antenne 2,4 GHz**.
- Lorsque `wlan0` fonctionne en **2,4 GHz**, les requêtes de scan actif (`SCAN_RSP`, indispensables pour lire le nom `S<hash16>C` du véhicule) sont perdues et les connexions GATT coupent systématiquement, **y compris avec BlueZ (`bluetoothctl`)**.
- **Dès que la bande 2,4 GHz est libérée (passage en Wi-Fi 5 GHz)**, la pile officielle `teslamotors/vehicle-command` fonctionne **nativement sans aucune modification** (`ScanningFilterPolicy=2` inclus).

### Règle d'architecture à retenir pour le projet
Pour garantir la fiabilité BLE sur Raspberry Pi, l'une des trois configurations suivantes est requise :
1. **Wi-Fi 5 GHz** *(Pi 3B+, 3A+, 4, 400, 5, CM4/CM5)*.
2. **Ethernet filaire** *(avec Wi-Fi désactivé)*.
3. **Dongle USB Bluetooth dédié (`hci1`)** *(indispensable sur les modèles 2,4 GHz uniquement comme le **Pi 3B** ou le **Pi Zero 2 W**, avec l'avantage de pouvoir être déporté hors d'un boîtier via une rallonge USB)*.

---

## 4. Prochain point de contrôle terrain (optionnel)
- Refaire une mesure `ble-probe` en **Wi-Fi 5 GHz** lorsque le véhicule est garé **dehors devant le garage**, afin de confirmer la stabilité GATT à distance réelle (autour de `-60 dBm`).
