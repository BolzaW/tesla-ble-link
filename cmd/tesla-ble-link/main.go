package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/BolzaW/tesla-ble-link/internal/api"
	"github.com/BolzaW/tesla-ble-link/internal/ble"
	"github.com/BolzaW/tesla-ble-link/internal/config"
	"github.com/BolzaW/tesla-ble-link/internal/mqtt"
	"github.com/BolzaW/tesla-ble-link/internal/vehicle"
	vcble "github.com/teslamotors/vehicle-command/pkg/connector/ble"
	"github.com/teslamotors/vehicle-command/pkg/protocol"
	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/keys"
	universal "github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/universalmessage"
	"github.com/teslamotors/vehicle-command/pkg/protocol/protobuf/vcsec"
	vcvehicle "github.com/teslamotors/vehicle-command/pkg/vehicle"
)

var version = "0.1.0-dev"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "erreur: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("sous-commande requise (keygen, pair, serve, version)")
	}

	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], stdout, stderr)
	case "pair":
		return runPair(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "tesla-ble-link %s\n", version)
		return nil
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("sous-commande inconnue: %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `tesla-ble-link %s — Passerelle autonome Tesla BLE -> MQTT / EVCC / HTTP

Usage:
  tesla-ble-link <commande> [options]

Commandes:
  keygen    Générer une paire de clés ECDSA P-256 (private.pem / public.pem)
  pair      Envoyer une demande d'appairage BLE (add-key-request) au véhicule
  status    Vérifier la clé et lire l'état VCSEC en BLE (sans réveiller le véhicule)
  serve     Démarrer le démon principal
  version   Afficher la version

Utiliser "tesla-ble-link <commande> -h" pour l'aide détaillée d'une commande.
`, version)
}

func runKeygen(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	privPath := fs.String("private", "private.pem", "Chemin de sortie de la clé privée (permissions 0600)")
	pubPath := fs.String("public", "public.pem", "Chemin de sortie de la clé publique (permissions 0644)")
	force := fs.Bool("force", false, "Écraser les fichiers existants si présents")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if err := generateKeyPair(*privPath, *pubPath, *force); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "Paire de clés EC P-256 générée avec succès :\n")
	fmt.Fprintf(stdout, "  Clé privée  : %s (0600)\n", *privPath)
	fmt.Fprintf(stdout, "  Clé publique: %s (0644)\n", *pubPath)
	return nil
}

func generateKeyPair(privPath, pubPath string, force bool) error {
	if !force {
		for _, p := range []string{privPath, pubPath} {
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("le fichier %q existe déjà (utiliser -force pour écraser)", p)
			}
		}
	}

	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("génération clé ECDSA P-256: %w", err)
	}

	privDER, err := x509.MarshalECPrivateKey(privKey)
	if err != nil {
		return fmt.Errorf("encodage clé privée: %w", err)
	}
	privPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: privDER,
	})

	pubDER, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
	if err != nil {
		return fmt.Errorf("encodage clé publique: %w", err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: pubDER,
	})

	for _, p := range []string{privPath, pubPath} {
		dir := filepath.Dir(p)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("création répertoire %q: %w", dir, err)
			}
		}
	}

	if err := os.WriteFile(privPath, privPEM, 0o600); err != nil {
		return fmt.Errorf("écriture %q: %w", privPath, err)
	}
	// Ensure strict 0600 even if file already existed with looser permissions.
	if err := os.Chmod(privPath, 0o600); err != nil {
		return fmt.Errorf("chmod 0600 %q: %w", privPath, err)
	}

	if err := os.WriteFile(pubPath, pubPEM, 0o644); err != nil {
		return fmt.Errorf("écriture %q: %w", pubPath, err)
	}

	return nil
}

func runPair(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Fichier de configuration TOML optionnel (fournit vin, adapter, key)")
	vinFlag := fs.String("vin", "", "VIN du véhicule Tesla (17 caractères)")
	adapterFlag := fs.String("adapter", "", "Adaptateur HCI (ex: hci0, hci1)")
	keyFlag := fs.String("key", "", "Chemin vers public.pem ou private.pem")
	roleFlag := fs.String("role", "owner", "Rôle de la clé: owner | driver | charging_manager")
	timeout := fs.Duration("timeout", 30*time.Second, "Timeout global de connexion et d'envoi BLE")

	if err := fs.Parse(args); err != nil {
		return err
	}

	vin := strings.ToUpper(strings.TrimSpace(*vinFlag))
	adapter := strings.TrimSpace(*adapterFlag)
	keyPath := strings.TrimSpace(*keyFlag)

	if *cfgPath != "" {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		if vin == "" {
			vin = cfg.BLE.VIN
		}
		if adapter == "" {
			adapter = cfg.BLE.Adapter
		}
		if keyPath == "" {
			keyPath = cfg.BLE.PrivateKeyPath
		}
	}
	if adapter == "" {
		adapter = "hci0"
	}

	if err := config.ValidateVIN(vin); err != nil {
		return err
	}
	if err := config.ValidateAdapter(adapter); err != nil {
		return err
	}
	if keyPath == "" {
		return errors.New("chemin de clé manquant (passer -key public.pem ou -config)")
	}

	role, err := parseKeyRole(*roleFlag)
	if err != nil {
		return err
	}

	pubKey, err := protocol.LoadPublicKey(keyPath)
	if err != nil {
		return fmt.Errorf("chargement clé publique depuis %q: %w", keyPath, err)
	}

	logger := newLogger(slog.LevelInfo, "text", stderr)
	logger.Info("envoi de la demande d'appairage BLE",
		"vin", vin,
		"beacon", vcble.VehicleLocalName(vin),
		"adapter", adapter,
		"role", *roleFlag,
	)

	if err := vcble.InitAdapterWithID(adapter); err != nil {
		if vcble.IsAdapterError(err) {
			return fmt.Errorf("%s", vcble.AdapterErrorHelpMessage(err))
		}
		return fmt.Errorf("initialisation adaptateur %s: %w", adapter, err)
	}
	defer func() {
		if err := vcble.CloseAdapter(); err != nil {
			logger.Warn("erreur fermeture adaptateur BLE", "error", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	conn, err := vcble.NewConnection(ctx, vin)
	if err != nil {
		return fmt.Errorf("connexion BLE vers %s: %w", vin, err)
	}
	defer conn.Close()

	car, err := vcvehicle.NewVehicle(conn, nil, nil)
	if err != nil {
		return fmt.Errorf("initialisation véhicule: %w", err)
	}
	if err := car.Connect(ctx); err != nil {
		return fmt.Errorf("démarrage session BLE: %w", err)
	}
	defer car.Disconnect()

	if err := car.SendAddKeyRequestWithRole(ctx, pubKey, role, vcsec.KeyFormFactor_KEY_FORM_FACTOR_CLOUD_KEY); err != nil {
		return fmt.Errorf("envoi add-key-request: %w", err)
	}

	fmt.Fprintf(stdout, "Demande d'appairage envoyée au véhicule %s !\n", vin)
	fmt.Fprintf(stdout, "Action requise dans le véhicule :\n")
	fmt.Fprintf(stdout, "  1. Pose ta carte NFC Tesla sur la console centrale.\n")
	fmt.Fprintf(stdout, "  2. Confirme l'ajout de la clé sur l'écran tactile.\n")
	return nil
}

func parseKeyRole(role string) (keys.Role, error) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return keys.Role_ROLE_OWNER, nil
	case "driver":
		return keys.Role_ROLE_DRIVER, nil
	case "charging_manager":
		return keys.Role_ROLE_CHARGING_MANAGER, nil
	default:
		return keys.Role_ROLE_NONE, fmt.Errorf("rôle invalide %q (attendu: owner, driver, charging_manager)", role)
	}
}

func runStatus(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "Fichier de configuration TOML optionnel (fournit vin, adapter, private_key_path)")
	vinFlag := fs.String("vin", "", "VIN du véhicule Tesla (17 caractères)")
	adapterFlag := fs.String("adapter", "", "Adaptateur HCI (ex: hci0, hci1)")
	keyFlag := fs.String("key", "", "Chemin vers private.pem")
	timeout := fs.Duration("timeout", 20*time.Second, "Timeout global BLE")

	if err := fs.Parse(args); err != nil {
		return err
	}

	vin := strings.ToUpper(strings.TrimSpace(*vinFlag))
	adapter := strings.TrimSpace(*adapterFlag)
	keyPath := strings.TrimSpace(*keyFlag)

	if *cfgPath != "" {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		if vin == "" {
			vin = cfg.BLE.VIN
		}
		if adapter == "" {
			adapter = cfg.BLE.Adapter
		}
		if keyPath == "" {
			keyPath = cfg.BLE.PrivateKeyPath
		}
	}
	if adapter == "" {
		adapter = "hci0"
	}

	if err := config.ValidateVIN(vin); err != nil {
		return err
	}
	if err := config.ValidateAdapter(adapter); err != nil {
		return err
	}
	if keyPath == "" {
		return errors.New("chemin de clé privée manquant (passer -key private.pem ou -config)")
	}

	privKey, err := protocol.LoadPrivateKey(keyPath)
	if err != nil {
		return fmt.Errorf("chargement clé privée %q: %w", keyPath, err)
	}

	logger := newLogger(slog.LevelInfo, "text", stderr)
	logger.Info("vérification clé & état VCSEC en BLE (sans réveil)",
		"vin", vin,
		"beacon", vcble.VehicleLocalName(vin),
		"adapter", adapter,
	)

	if err := vcble.InitAdapterWithID(adapter); err != nil {
		if vcble.IsAdapterError(err) {
			return fmt.Errorf("%s", vcble.AdapterErrorHelpMessage(err))
		}
		return fmt.Errorf("initialisation adaptateur %s: %w", adapter, err)
	}
	defer func() {
		if err := vcble.CloseAdapter(); err != nil {
			logger.Warn("erreur fermeture adaptateur BLE", "error", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	scanRes, err := vcble.ScanVehicleBeacon(ctx, vin)
	if err != nil {
		return fmt.Errorf("scan BLE %s: %w", vin, err)
	}

	conn, err := vcble.NewConnectionFromScanResult(ctx, vin, scanRes)
	if err != nil {
		return fmt.Errorf("connexion BLE vers %s: %w", vin, err)
	}
	defer conn.Close()

	car, err := vcvehicle.NewVehicle(conn, privKey, nil)
	if err != nil {
		return fmt.Errorf("initialisation véhicule: %w", err)
	}
	if err := car.Connect(ctx); err != nil {
		return fmt.Errorf("démarrage session BLE: %w", err)
	}
	defer car.Disconnect()

	// Handshake uniquement sur VCSEC : valide l'appairage cryptographique sans réveiller l'Infotainment.
	if err := car.StartSession(ctx, []universal.Domain{universal.Domain_DOMAIN_VEHICLE_SECURITY}); err != nil {
		return fmt.Errorf("authentification VCSEC échouée (clé non appairée ?): %w", err)
	}

	st, err := car.BodyControllerState(ctx)
	if err != nil {
		return fmt.Errorf("lecture BodyControllerState: %w", err)
	}

	fmt.Fprintf(stdout, "Authentification VCSEC : OK (clé reconnue par %s)\n", vin)
	fmt.Fprintf(stdout, "Adresse BLE            : %s (RSSI %d dBm)\n", scanRes.Address, scanRes.RSSI)
	fmt.Fprintf(stdout, "État veille véhicule   : %s\n", st.GetVehicleSleepStatus().String())
	fmt.Fprintf(stdout, "Verrouillage           : %s\n", st.GetVehicleLockState().String())
	if cs := st.GetClosureStatuses(); cs != nil {
		fmt.Fprintf(stdout, "Porte de charge        : %s\n", cs.GetChargePort().String())
	}
	return nil
}

func runServe(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/etc/tesla-ble-link/tesla-ble-link.toml", "Chemin du fichier de configuration TOML")
	logLevelOverride := fs.String("log-level", "", "Surcharge du niveau de log (debug|info|warn|error)")
	logFormatOverride := fs.String("log-format", "", "Surcharge du format de log (text|json)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}

	levelStr := cfg.General.LogLevel
	if *logLevelOverride != "" {
		levelStr = *logLevelOverride
	}
	formatStr := cfg.General.LogFormat
	if *logFormatOverride != "" {
		formatStr = *logFormatOverride
	}

	lvl, err := config.ParseLogLevel(levelStr)
	if err != nil {
		return err
	}
	if formatStr != "text" && formatStr != "json" {
		return fmt.Errorf("format de log invalide %q (attendu: text ou json)", formatStr)
	}

	logger := newLogger(lvl, formatStr, stdout)
	slog.SetDefault(logger)

	privKey, err := protocol.LoadPrivateKey(cfg.BLE.PrivateKeyPath)
	if err != nil {
		return fmt.Errorf("chargement clé privée %q: %w", cfg.BLE.PrivateKeyPath, err)
	}

	bleClient, err := ble.NewVehicleCommandClient(ble.AdapterConfig{
		VIN:            cfg.BLE.VIN,
		Adapter:        cfg.BLE.Adapter,
		PrivateKeyPath: cfg.BLE.PrivateKeyPath,
		CommandTimeout: cfg.BLE.CommandTimeout(),
		IdleDisconnect: cfg.BLE.IdleDisconnect(),
	}, privKey, logger)
	if err != nil {
		return err
	}
	defer func() {
		if err := bleClient.Close(); err != nil {
			logger.Warn("erreur fermeture client BLE", "error", err)
		}
	}()

	ctrl := vehicle.NewController(bleClient, vehicle.PollerConfig{
		VCSECInterval:        cfg.Polling.VCSECInterval(),
		InfotainmentInterval: cfg.Polling.InfotainmentInterval(),
		ChargingInterval:     cfg.Polling.ChargingInterval(),
		AwayInterval:         cfg.Polling.AwayInterval(),
		CommandTimeout:       cfg.BLE.CommandTimeout(),
		WakeOnCommand:        cfg.Polling.WakeOnCommand,
	}, logger)

	mqttClient := mqtt.NewClient(cfg.MQTT, cfg.BLE.VIN, version, ctrl, logger)
	ctrl.StateMachine().SetOnChange(mqttClient.PublishSnapshot)
	defer mqttClient.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("démarrage tesla-ble-link",
		"version", version,
		"vin", cfg.BLE.VIN,
		"beacon", vcble.VehicleLocalName(cfg.BLE.VIN),
		"adapter", cfg.BLE.Adapter,
		"mqtt_broker", cfg.MQTT.Broker,
		"ha_discovery", cfg.MQTT.HADiscovery,
		"allow_unlock", cfg.MQTT.AllowUnlock,
		"http_enabled", cfg.HTTP.Enabled,
		"http_listen", cfg.HTTP.Listen,
		"wake_on_command", cfg.Polling.WakeOnCommand,
	)

	connectCtx, cancelConnect := context.WithTimeout(ctx, 15*time.Second)
	if err := mqttClient.Connect(connectCtx); err != nil {
		logger.Warn("connexion MQTT initiale différée (reconnexion auto active)", "error", err)
	}
	cancelConnect()

	var httpDone chan error
	if cfg.HTTP.Enabled {
		httpSrv := api.NewServer(api.Config{
			Listen:  cfg.HTTP.Listen,
			VIN:     cfg.BLE.VIN,
			Adapter: cfg.BLE.Adapter,
			Version: version,
		}, ctrl, mqttClient, logger)
		httpDone = make(chan error, 1)
		go func() {
			httpDone <- httpSrv.Start(ctx)
		}()
	}

	err = ctrl.Run(ctx)
	if httpDone != nil {
		if httpErr := <-httpDone; httpErr != nil {
			logger.Warn("erreur arrêt serveur HTTP", "error", httpErr)
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	logger.Info("signal d'arrêt reçu, fermeture propre")
	return nil
}

func newLogger(level slog.Level, format string, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level}
	if format == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
