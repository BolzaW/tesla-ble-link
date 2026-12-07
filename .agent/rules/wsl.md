---
trigger: always_on
---

# Environnement de développement : WSL uniquement

Tout le développement, la compilation, les tests (`go test`, `go vet`, `go build`), et les commandes système de ce projet (`tesla-ble-link`) doivent être exécutés **spécifiquement dans WSL** (Windows Subsystem for Linux), en utilisant `wsl ...` depuis le shell si nécessaire.

- Ne pas utiliser l'environnement Windows natif pour Go ou les outils Linux (capabilities, sockets HCI, cross-compilation).
- Utiliser les chemins et outils Linux via WSL.
