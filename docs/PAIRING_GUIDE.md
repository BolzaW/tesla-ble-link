# Guide d'appairage BLE — `tesla-ble-link`

Ce guide explique comment générer la paire de clés ECDSA P-256 et l'enregistrer sur votre véhicule Tesla via Bluetooth Low Energy (BLE), sans passer par le cloud Tesla.

---

## Pré-requis avant de commencer

1. **Adaptateur BLE prêt :** Sur Raspberry Pi, assurez-vous de ne **pas** utiliser le Wi-Fi 2,4 GHz en même temps que le Bluetooth intégré `hci0` (voir [OVERLAYFS_RASPBERRY_PI.md](OVERLAYFS_RASPBERRY_PI.md) et [PHASE0_REPORT.md](PHASE0_REPORT.md)). Utilisez le **Wi-Fi 5 GHz**, l'**Ethernet** ou un **dongle USB Bluetooth dédié (`hci1`)**.
2. **Carte-clé NFC Tesla** en main (indispensable pour autoriser une nouvelle clé dans le véhicule).
3. **Limite des 3 connexions BLE simultanées :** Une Tesla n'accepte qu'un maximum de **3 appareils BLE connectés simultanément** (ex. deux téléphones + un accessoire type S3XY Commander). Si `pair` retourne `the vehicle is already connected to the maximum number of BLE devices`, coupez temporairement le Bluetooth d'un téléphone pendant 1 minute le temps de l'appairage.

---

## Étape 1 — Générer la paire de clés (`keygen`)

Sur le Raspberry Pi (sur la partition persistante, avant d'activer OverlayFS) :

```bash
sudo mkdir -p /opt/tesla-ble-link
sudo /opt/tesla-ble-link/tesla-ble-link keygen \
  -private /opt/tesla-ble-link/private.pem \
  -public /opt/tesla-ble-link/public.pem
```

- `private.pem` est créée en permissions **`0600`** : ne la partagez jamais.
- `public.pem` contient uniquement la clé publique envoyée au véhicule.

---

## Étape 2 — Envoyer la demande d'appairage (`pair`)

1. Réveillez le véhicule (ouvrez une porte ou asseyez-vous devant l'écran central allumé).
2. Depuis le Raspberry Pi, envoyez `add-key-request` (vous pouvez préfixer par `sleep 30 &&` si vous lancez la commande à distance depuis la maison pour avoir le temps d'arriver dans la voiture) :

```bash
sudo /opt/tesla-ble-link/tesla-ble-link pair \
  -vin <VOTRE_VIN_17_CARACTERES> \
  -adapter hci0 \
  -key /opt/tesla-ble-link/public.pem \
  -role owner \
  -timeout 2m
```

*(Rôles disponibles : `owner` par défaut, `driver`, ou `charging_manager`.)*

---

## Étape 3 — Confirmer avec la carte NFC dans le véhicule

> [!IMPORTANT]
> Sur Tesla, l'écran n'affiche rien tant que vous n'avez pas posé la carte NFC sur la console centrale.

1. Dans les **~20 à 30 secondes** suivant l'affichage de `Demande d'appairage envoyée`, **posez votre carte-clé NFC** sur le lecteur de la console centrale (derrière les porte-gobelets).
2. Une fenêtre de confirmation apparaît sur l'écran tactile : touchez **Confirmer**.
3. Dans **Contrôles > Verrous**, la nouvelle clé apparaît (souvent sous le nom *« Clé inconnue »* ou *« Cloud Key »*). Vous pouvez la renommer via l'icône crayon (ex. `tesla-ble-link`).

---

## Étape 4 — Vérifier l'authentification (`status`)

Vérifiez immédiatement depuis le Raspberry Pi que la clé est reconnue par le véhicule **sans réveiller l'Infotainment** :

```bash
sudo /opt/tesla-ble-link/tesla-ble-link status \
  -vin <VOTRE_VIN_17_CARACTERES> \
  -adapter hci0 \
  -key /opt/tesla-ble-link/private.pem
```

Sortie attendue :
```text
Authentification VCSEC : OK (clé reconnue par <VIN>)
Adresse BLE            : XX:XX:XX:XX:XX:XX (RSSI -50 dBm)
État veille véhicule   : VEHICLE_SLEEP_STATUS_AWAKE
Verrouillage           : VEHICLELOCKSTATE_LOCKED
```
