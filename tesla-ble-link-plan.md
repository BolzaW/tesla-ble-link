# Plan de développement — `tesla-ble-link` (Go Standalone)

## 1. Présentation & Objectifs

**`tesla-ble-link`** est une passerelle Linux autonome écrite en **Go**, compilée sous forme d'un **unique binaire natif sans Docker ni dépendances externes**. Elle permet de piloter et superviser localement un véhicule Tesla via **Bluetooth Low Energy (BLE)** depuis un Raspberry Pi (y compris celui du kit de communication d'une borne de recharge comme avec `greenup-link`) et d'exposer les états et commandes vers **MQTT (Home Assistant Auto-Discovery)**, **EVCC** et une **API HTTP légère**.

### Choix fondateurs
- **SDK officiel en bibliothèque :** Importation directe de `github.com/teslamotors/vehicle-command` (`pkg/connector/ble` et `pkg/vehicle`) — *zéro* réécriture de la couche crypto (ECDH P-256, HMAC, AES-GCM) ni des schémas Protobuf, et *zéro* appel CLI externe (`tesla-control`).
- **Go pur (`CGO_ENABLED=0`) :** Sur Linux, `vehicle-command` s'appuie sur des sockets HCI bruts (`pkg/connector/ble/device_linux.go`), permettant une compilation croisée triviale pour ARM64 (`aarch64`) et ARMv7 (`arm`) sans toolchain C.
- **Stateless & OverlayFS-ready :** Aucune écriture disque requise en fonctionnement nominal (clé privée PEM et configuration lues en lecture seule), empreinte mémoire cible de **15 à 30 Mo de RAM**.
- **Discipline énergétique issue d'`esphome-tesla-ble` :** Machine à états stricte séparant **VCSEC** (contrôleur basse conso toujours joignable) et **Infotainment** (ne jamais empêcher la voiture de dormir ni vider la batterie 12V/HT).

---

## 2. Architecture Technique & Stack Go

### Flux de données

```mermaid
flowchart LR
    Car["Véhicule Tesla (BLE GATT)"] <-->|"Sockets HCI bruts (hci0)"| BLE["Module BLE & Session (vehicle-command)"]
    BLE <-->|"Requêtes VCSEC / Infotainment"| FSM["Machine à états & File sérialisée"]
    FSM <-->|"États & Commandes"| MQTT["Client MQTT (HA Auto-Discovery + EVCC)"]
    FSM -->|"Lecture seule (/status, /health)"| HTTP["API HTTP légère (Optionnelle)"]
    MQTT <-->|"Topics MQTT"| Broker["Broker MQTT (Mosquitto)"]
    Broker <--> HA["Home Assistant / EVCC"]
```

### Stack & Dépendances Go recommandées
| Rôle | Package | Justification |
| :--- | :--- | :--- |
| **Protocole & BLE Tesla** | `github.com/teslamotors/vehicle-command` | Source de vérité officielle (crypto, Protobuf, BLE Linux). |
| **Client MQTT** | `github.com/eclipse/paho.mqtt.golang` | Standard éprouvé en Go, support LWT et reconnexion auto. |
| **Configuration** | `github.com/BurntSushi/toml` | Cohérence directe avec `greenup-link` (`*.toml`), lisible et strict. |
| **Logging structuré** | `log/slog` *(stdlib Go)* | Zéro dépendance, niveaux dynamiques (`DEBUG`/`INFO`/`WARN`/`ERROR`), format texte ou JSON. |
| **HTTP / Santé** | `net/http` *(stdlib Go)* | Endpoints `/health` et `/status` sans framework lourd. |

### Arborescence cible du dépôt

```text
tesla-ble-link/
├── cmd/
│   └── tesla-ble-link/
│       └── main.go              # Point d'entrée CLI (serve, keygen, pair, status)
├── internal/
│   ├── config/
│   │   └── config.go            # Chargement et validation du fichier TOML
│   ├── ble/
│   │   ├── client.go            # Interface abstraite (pour mock) + implémentation vehicle-command
│   │   └── adapter.go           # Sélection interface HCI (hci0, timeouts, gestion scan)
│   ├── vehicle/
│   │   ├── state_machine.go     # Machine à états (Asleep/Awake/Charging/Presence)
│   │   ├── queue.go             # File de commandes sérialisée + anti-flooding / backoff
│   │   └── poller.go            # Ordonnancement différentiel VCSEC vs Infotainment
│   ├── mqtt/
│   │   ├── client.go            # Connexion MQTT, LWT, souscription commandes
│   │   ├── discovery.go         # Payloads Home Assistant MQTT Auto-Discovery
│   │   └── topics.go            # Définition centralisée des topics & mapping EVCC
│   └── api/
│       └── server.go            # Serveur HTTP léger (/health, /status, métriques simples)
├── deploy/
│   ├── systemd/
│   │   └── tesla-ble-link.service
│   └── tesla-ble-link.toml.example
├── docs/
│   ├── PAIRING_GUIDE.md
│   ├── OVERLAYFS_RASPBERRY_PI.md
│   └── EVCC_INTEGRATION.md
├── .github/
│   ├── workflows/
│   │   ├── ci.yml               # go vet, go test -race, build arm64/armv7
│   │   └── release.yml          # Publication binaires + checksums SHA256
│   └── dependabot.yml           # Suivi automatique de teslamotors/vehicle-command
├── go.mod
├── go.sum
├── LICENSE                      # MIT ou Apache-2.0
└── README.md
```

---

## 3. Contraintes Critiques & Leçons d'`esphome-tesla-ble`

> [!IMPORTANT]
> La réussite du projet ne dépend pas du protocole (déjà fourni par `vehicle-command`), mais de la **gestion fine de la veille, des timeouts BLE et de la concurrence Linux**.

### 3.1. Séparation stricte VCSEC vs Infotainment
- **VCSEC (Vehicle Security Controller) :** Tourne sur un microcontrôleur basse consommation toujours actif dans le véhicule. Interroger l'état de verrouillage, l'état veille/réveil ou la présence **ne réveille pas la voiture**.
- **Infotainment (Car Server) :** Fournit le SoC batterie, l'ampérage/puissance de charge et les contrôles clim/charge. **Toute requête Infotainment alors que le véhicule s'endort ou dort le réveille ou bloque son passage en veille.**
- **Règle d'or (`NO_WAKE_SKIP`) :** Tant que VCSEC indique que le véhicule est endormi (`Asleep`), **aucun poll Infotainment** n'est envoyé, sauf si une commande explicite `wake` ou une action nécessitant le réveil (`wake_on_command = true`) est demandée par l'utilisateur.

### 3.2. Piège du véhicule déverrouillé dans le garage
- Dans `esphome-tesla-ble` (issue connue), considérer que « déverrouillé = actif » empêchait la voiture de s'endormir lorsqu'elle restait garée déverrouillée à la maison.
- **Correction dès le design :** L'état `is_unlocked` ne doit **pas** forcer le polling Infotainment actif en continu. On s'appuie sur le statut réel de veille remonté par VCSEC (`vehicleSleepStatus`) et sur la détection d'une session de charge active pour décider de la cadence d'interrogation Infotainment.

### 3.3. Prévention du BLE Lockout (Anti-flooding)
- Si des automatisations (Home Assistant, EVCC) envoient des commandes répétées (ex. ajuster le courant toutes les 5 s) alors que la voiture est hors de portée ou en train de s'endormir, la pile BLE de la Tesla peut temporairement ignorer toute nouvelle connexion.
- **Mesures intégrées :**
  - **File de commandes unique et sérialisée** (une seule opération BLE à la fois, déduplication des consignes identiques consécutives comme deux `set_charging_amps(10)` rapprochés).
  - **Backoff exponentiel** en cas d'échec ou de timeout BLE (ex. `5s → 15s → 45s → pause`).
  - **Rejet rapide** des commandes Infotainment si la voiture est endormie et que l'option `auto_wake` n'est pas activée pour cette commande.

### 3.4. Limite des 3 connexions BLE simultanées
- Une Tesla n'accepte qu'un maximum d'environ **3 connexions BLE concurrentes** (téléphone, montre, clé, Raspberry Pi).
- Le démon ne doit **pas** squatter inutilement un slot BLE quand aucune requête n'est nécessaire : établir la session proprement pour les échanges ou la relâcher après un court idle timeout configurable (ex. 10–30 s d'inactivité), tout en maintenant le scan passif ou l'intervalle VCSEC configuré.

### 3.5. Spécificités Linux & Raspberry Pi
- **Permissions sans `root` :** Utiliser les capabilities Linux sur le binaire (`sudo setcap 'cap_net_raw,cap_net_admin+eip' /usr/local/bin/tesla-ble-link`) et dans l'unité `systemd` (`AmbientCapabilities=CAP_NET_RAW CAP_NET_ADMIN`) pour accéder aux sockets HCI bruts.
- **Cohabitation BlueZ / Adaptateur :** Permettre la sélection explicite de l'interface (`hci0`, `hci1` si dongle USB externe pour améliorer la portée hors du boîtier de la borne). Documenter la désactivation de l'économie d'énergie Bluetooth/USB sur le Pi.
- **Mode OverlayFS :** Aucun fichier d'état mutable obligatoire ; les clés (`private.pem`, `public.pem`) sont générées une fois en phase d'installation sur la partition persistante et montées en lecture seule.

---

## 4. Plan de Développement par Phases

### Phase 0 — Validation matérielle & environnement (Pré-requis)
- [ ] Vérifier l'adaptateur Bluetooth du Raspberry Pi dans le boîtier de la borne (`hciconfig -a` / `btmgmt info`).
- [ ] Tester la portée et la stabilité RSSI réelle jusqu'au véhicule garé à l'aide d'un test rapide avec `tesla-control -ble` (sans encore écrire de code applicatif).
- [ ] Décider si l'antenne interne du Pi suffit ou si un petit dongle USB déporté (`hci1`) est préférable.

### Phase 1 — Socle Go, Configuration & CLI d'appairage (`v0.1.0`)
- [ ] Initialiser le module Go (`go mod init ...`) avec Go récent et importer `github.com/teslamotors/vehicle-command`.
- [ ] Implémenter `internal/config` (parsing TOML + validation VIN, chemin clé privée, adaptateur HCI, broker MQTT, intervalles de polling).
- [ ] Implémenter les sous-commandes CLI dans `cmd/tesla-ble-link` :
  - `keygen` : génération de la paire de clés EC P-256 (`private.pem` / `public.pem`) avec permissions `0600`.
  - `pair` : envoi de `add-key-request` en BLE pour autoriser la clé sur la voiture via carte NFC.
  - `serve` : lancement du démon principal avec gestion propre des signaux (`SIGINT`, `SIGTERM` via `signal.NotifyContext`).
- [ ] Mettre en place le logger structuré `log/slog` (niveau configurable à chaud ou via config/CLI).

### Phase 2 — Cœur BLE & Machine à états véhicule (`v0.3.0`)
- [ ] Définir une interface Go abstraite dans `internal/ble` encapsulant les opérations `vehicle-command` (scan/présence, connexion, requête VCSEC, requête Infotainment, commandes).
- [ ] Implémenter la **machine à états** (`internal/vehicle/state_machine.go`) :
  - États principaux : `Unknown`, `Away` (hors portée BLE), `Asleep`, `Awake`, `Charging`.
  - Transitions propres selon les réponses VCSEC, le RSSI et les timeouts.
- [ ] Implémenter le **poller différentiel** (`internal/vehicle/poller.go`) :
  - **Scan / VCSEC** : fréquence modérée (ex. `30s`–`60s` quand présent, `120s` si absent) sans réveiller la voiture.
  - **Infotainment** : uniquement si `Awake` ou `Charging` (ex. `60s` au repos éveillé, `15s`–`30s` en charge).
- [ ] Implémenter la **file de commandes sérialisée** (`internal/vehicle/queue.go`) avec déduplication, timeouts stricts et backoff anti-lockout.

### Phase 3 — Pont MQTT & Home Assistant Auto-Discovery (`v0.6.0`)
- [ ] Implémenter `internal/mqtt/client.go` avec reconnexion automatique, QoS 1 sur les commandes et **Last Will and Testament (LWT)** sur `<prefix>/availability` (`online` / `offline`).
- [ ] Publier les payloads **Home Assistant Auto-Discovery** (`homeassistant/<component>/<node_id>/<object_id>/config` avec `retain: true`) :
  - **Capteurs / Binary Sensors :** `presence`, `asleep`, `locked`, `charge_port_door`, `soc` (%), `charging_state`, `charge_current` (A), `charge_limit` (%), `charger_power` (kW), `rssi` (dBm).
  - **Contrôles :** `switch` (charge start/stop, climatisation), `lock` (verrouillage/déverrouillage), `number` (courant de charge 5–32 A, limite SoC 50–100 %), `button` (`wake`, `open_charge_port`, `force_poll`).
- [ ] Ajouter une garde de sécurité configurable (`allow_wake_on_command`, liste blanche/optionnelle de commandes sensibles comme `unlock`).

### Phase 4 — Intégration EVCC & API HTTP légère (`v0.9.0`)
- [ ] Valider et documenter l'intégration avec **EVCC** via véhicule `custom` en MQTT (ou HTTP) :
  - Lecture fiable du **SoC (%)**, du statut de charge et de la limite cible.
  - Pilotage optionnel de la consigne d'ampérage côté voiture ou réveil ponctuel avant début de charge solaire.
- [ ] Ajouter un serveur HTTP minimaliste (`internal/api/server.go`, activable/désactivable en config) exposant :
  - `GET /health` (état MQTT + état adaptateur BLE).
  - `GET /status` (JSON complet de l'état véhicule en cache, utile pour scripts/monitoring/EVCC sans toucher au BLE).

### Phase 5 — Packaging, Déploiement Pi & CI/CD (`v1.0.0`)
- [ ] Rédiger le script / Makefile de cross-compilation (`CGO_ENABLED=0`) :
  - `GOOS=linux GOARCH=arm64 go build -ldflags="-s -w"` (Raspberry Pi OS 64-bit).
  - `GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="-s -w"` (Raspbian 32-bit legacy / Pi Zero 2 / KitCom).
- [ ] Fournir l'unité `systemd` durcie (`NoNewPrivileges=true`, `AmbientCapabilities=CAP_NET_RAW CAP_NET_ADMIN`, `ProtectSystem=strict`).
- [ ] Rédiger la documentation complète (`PAIRING_GUIDE.md`, `OVERLAYFS_RASPBERRY_PI.md`, `EVCC_INTEGRATION.md`, `README.md`).
- [ ] Configurer **GitHub Actions** (`ci.yml` avec `go vet` + `go test -race`, `release.yml` sur tags `v*`) et **Dependabot** (`gomod` hebdomadaire pour suivre automatiquement les mises à jour de `teslamotors/vehicle-command`).

---

## 5. Exemple de Configuration & Convention MQTT

### Exemple `tesla-ble-link.toml`

```toml
[general]
log_level = "info"           # debug | info | warn | error
log_format = "text"          # text | json

[ble]
vin = "LRW3E7..."
adapter = "hci0"
private_key_path = "/etc/tesla-ble-link/private.pem"
command_timeout_sec = 10
idle_disconnect_sec = 15

[polling]
vcsec_interval_sec = 60          # Interrogé sans réveiller la voiture
infotainment_interval_sec = 60   # Uniquement si voiture éveillée
charging_interval_sec = 20       # Cadence pendant une charge active
away_interval_sec = 120          # Quand hors de portée BLE
wake_on_command = false          # Sécurité : ne réveille que sur commande wake explicite

[mqtt]
broker = "tcp://192.168.1.10:1883"
username = "mqtt_user"
password = "mqtt_password"
base_topic = "tesla-ble-link"
ha_discovery = true
ha_discovery_prefix = "homeassistant"

[http]
enabled = true
listen = "0.0.0.0:8088"
```

### Convention de topics MQTT
- `tesla-ble-link/<vin>/availability` → `online` / `offline` (LWT)
- `tesla-ble-link/<vin>/state/vcsec` → JSON (`asleep`, `locked`, `presence`, `rssi`, `updated_at`)
- `tesla-ble-link/<vin>/state/charge` → JSON (`soc`, `charging_state`, `charge_amps`, `charge_limit_soc`, `charger_power_kw`, `updated_at`)
- `tesla-ble-link/<vin>/command/<action>` → ex. `wake`, `lock`, `unlock`, `charge_start`, `charge_stop`, `set_amps`, `set_limit`, `charge_port_open`, `climate_on`, `climate_off`

---

## 6. Stratégie de Tests & Validation Terrain

1. **Tests unitaires automatisés (`go test -race ./...`) :**
   - Mock complet de l'interface `ble.Client` pour tester toutes les transitions de la machine à états (passage `Awake → Asleep`, voiture déverrouillée au garage, déduplication de file, backoff anti-lockout).
   - Tests de génération des payloads JSON Home Assistant Auto-Discovery et du parser de configuration TOML.
2. **Test d'endormissement sur 24 heures (validation critique sur véhicule réel) :**
   - Laisser la voiture stationnée (verrouillée puis déverrouillée selon tes habitudes) avec `tesla-ble-link` actif en continu.
   - Vérifier dans les logs et sur le véhicule que **0 réveil intempestif** et **0 perte de batterie anormale** ne se produisent sur 24h.
   - Valider le réveil propre sur commande `wake`, le lancement d'une charge et l'ajustement dynamique d'ampérage piloté depuis EVCC / Home Assistant.
