# Intégration EVCC (`tesla-ble-link`)

`tesla-ble-link` expose le **SoC (%)**, la **limite de charge (%)**, le **statut de charge** et les commandes utiles (`wake`, `set_amps`, `charge_start`, `charge_stop`) sans jamais réveiller la voiture inutilement lorsqu'elle dort.

Deux modes d'intégration sont possibles avec **EVCC** : **via MQTT** (recommandé, temps réel + commandes) ou **via l'API HTTP légère** (lecture seule en cache, zéro dépendance MQTT).

---

## Option 1 (Recommandée) : Véhicule `custom` EVCC via MQTT

Remplace `<VIN>` par le VIN en majuscules de ton véhicule (ex. `LRW3E7FA1MC000000`) et `tesla-ble-link` par ton `base_topic` configuré.

```yaml
vehicles:
  - name: tesla_ble
    type: custom
    title: Tesla Model 3 (BLE)
    capacity: 60 # Capacité utile batterie en kWh (adapter selon modèle)
    phases: 1    # 1 (monophasé / prise Green'Up) ou 3 (triphasé)

    # Niveau de batterie (SoC en %)
    soc:
      source: mqtt
      topic: tesla-ble-link/<VIN>/state/charge
      jq: .soc
      timeout: 24h # Conserve la dernière valeur connue pendant la veille de la voiture

    # Limite de charge configurée dans le véhicule (%)
    limitSoc:
      source: mqtt
      topic: tesla-ble-link/<VIN>/state/charge
      jq: .charge_limit_soc
      timeout: 24h

    # Statut de charge EVCC (A = débranché, B = branché, C = en charge)
    status:
      source: mqtt
      topic: tesla-ble-link/<VIN>/state/charge
      jq: |
        if .charging_state == "Charging" or .charging_state == "Starting" then "C"
        elif .charging_state == "Disconnected" then "A"
        else "B" end
      timeout: 24h

    # Optionnel : réveil ponctuel avant lancement d'une charge solaire
    wakeup:
      source: mqtt
      topic: tesla-ble-link/<VIN>/command/wake
      payload: "PRESS"
```

### Pilotage optionnel de l'ampérage côté véhicule (prise renforcée / Green'Up)
Si ta borne/prise ne supporte pas le réglage dynamique de courant (ex. prise Green'Up pilotée par relais ON/OFF), EVCC peut ajuster directement le courant côté Tesla via `set_amps` (5 à 32 A) :
- Topic commande courant : `tesla-ble-link/<VIN>/command/set_amps` (payload entier `5`..`32`).
- `tesla-ble-link` déduplique automatiquement les consignes rapprochées pour éviter le BLE lockout.

---

## Option 2 : Véhicule `custom` EVCC via HTTP (`/status`)

L'endpoint `GET /status` lit **uniquement le cache mémoire** de `tesla-ble-link` : il ne déclenche **jamais** d'appel BLE ni de réveil.

```yaml
vehicles:
  - name: tesla_ble_http
    type: custom
    title: Tesla Model 3 (BLE HTTP)
    capacity: 60
    cache: 30s

    soc:
      source: http
      uri: http://<IP_RASPBERRY_PI>:8088/status
      jq: .vehicle.charge.soc

    limitSoc:
      source: http
      uri: http://<IP_RASPBERRY_PI>:8088/status
      jq: .vehicle.charge.charge_limit_soc

    status:
      source: http
      uri: http://<IP_RASPBERRY_PI>:8088/status
      jq: |
        if .vehicle.charge.charging_state == "Charging" or .vehicle.charge.charging_state == "Starting" then "C"
        elif .vehicle.charge.charging_state == "Disconnected" then "A"
        else "B" end
```

---

## Supervision (`/health`)
Pour vérifier la santé de la passerelle (statut MQTT + adaptateur BLE + état véhicule) :
```bash
curl -s http://<IP_RASPBERRY_PI>:8088/health | jq .
```
- Retourne **HTTP 200** (`"status": "ok"`) lorsque le broker MQTT est connecté.
- Retourne **HTTP 503** (`"status": "degraded"`) si la connexion MQTT est interrompue.
