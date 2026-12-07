package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	goble "github.com/go-ble/ble"
	"github.com/go-ble/ble/linux"
	"github.com/go-ble/ble/linux/hci"
	"github.com/go-ble/ble/linux/hci/cmd"
	"github.com/teslamotors/vehicle-command/pkg/connector/ble"
)

func main() {
	vin := flag.String("vin", "", "VIN du véhicule Tesla (obligatoire)")
	mac := flag.String("mac", "", "Adresse MAC cible optionnelle (ex: 60:98:66:31:7d:d4) pour inspecter ses paquets / tester -connect")
	adapter := flag.String("adapter", "hci0", "Adaptateur HCI (ex: hci0, hci1)")
	duration := flag.Duration("duration", 30*time.Second, "Durée totale du scan de portée")
	scanTimeout := flag.Duration("timeout", 5*time.Second, "Timeout par tentative de scan")
	interval := flag.Duration("interval", 500*time.Millisecond, "Pause entre deux captures de balise")
	testConnect := flag.Bool("connect", false, "Tester aussi une connexion GATT bidirectionnelle (sans clé)")
	vcScan := flag.Bool("vc-scan", false, "Utiliser le scan natif de vehicle-command (ScanningFilterPolicy=2)")
	debugScan := flag.Bool("debug", false, "Afficher les annonces BLE reçues (debug)")
	flag.Parse()

	if *vin == "" {
		fmt.Fprintln(os.Stderr, "Erreur: le paramètre -vin est obligatoire.")
		flag.Usage()
		os.Exit(2)
	}

	localName := ble.VehicleLocalName(*vin)
	fmt.Printf("=== Test de portée BLE Tesla (Phase 0) ===\n")
	fmt.Printf("VIN        : %s\n", *vin)
	fmt.Printf("Balise BLE : %s\n", localName)
	fmt.Printf("Adaptateur : %s\n", *adapter)
	fmt.Printf("Durée      : %s\n", *duration)
	if *vcScan {
		fmt.Printf("Mode scan  : vehicle-command (ScanningFilterPolicy=2)\n\n")
	} else {
		fmt.Printf("Mode scan  : go-ble direct (ScanningFilterPolicy=0)\n\n")
	}

	var rawDev goble.Device
	if *vcScan {
		if *adapter != "" {
			if err := ble.InitAdapterWithID(*adapter); err != nil {
				if ble.IsAdapterError(err) {
					fmt.Fprintln(os.Stderr, ble.AdapterErrorHelpMessage(err))
				} else {
					fmt.Fprintf(os.Stderr, "Erreur initialisation adaptateur %s: %v\n", *adapter, err)
				}
				os.Exit(1)
			}
		}
		defer func() {
			if err := ble.CloseAdapter(); err != nil {
				fmt.Fprintf(os.Stderr, "Avertissement fermeture adaptateur: %v\n", err)
			}
		}()
	} else {
		var err error
		rawDev, err = initRawAdapter(*adapter)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Erreur initialisation adaptateur %s: %v\n", *adapter, err)
			os.Exit(1)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	deadline := time.Now().Add(*duration)
	var samples []int16
	var lastResult *ble.ScanResult
	var timeouts int

	for time.Now().Before(deadline) && ctx.Err() == nil {
		remaining := time.Until(deadline)
		attemptTimeout := *scanTimeout
		if remaining < attemptTimeout {
			attemptTimeout = remaining
		}
		if attemptTimeout <= 0 {
			break
		}

		scanCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		start := time.Now()
		var res *ble.ScanResult
		var err error
		if *vcScan {
			res, err = ble.ScanVehicleBeacon(scanCtx, *vin)
		} else {
			res, err = scanWithPolicy0(scanCtx, rawDev, localName, strings.ToLower(*mac), *debugScan)
		}
		elapsed := time.Since(start).Round(time.Millisecond)
		cancel()

		now := time.Now().Format("15:04:05.000")
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			timeouts++
			fmt.Printf("[%s] TIMEOUT (%s) : balise %s non reçue (%v)\n", now, elapsed, localName, err)
		} else {
			samples = append(samples, res.RSSI)
			lastResult = res
			fmt.Printf("[%s] REÇU (%s) | MAC=%s | RSSI=%d dBm | Connectable=%v\n",
				now, elapsed, res.Address, res.RSSI, res.Connectable)
		}

		select {
		case <-ctx.Done():
		case <-time.After(*interval):
		}
	}

	if rawDev != nil {
		_ = rawDev.Stop()
	}

	printSummary(samples, timeouts)

	if *testConnect && lastResult == nil && *mac != "" && ctx.Err() == nil {
		lastResult = &ble.ScanResult{
			Address:     strings.ToLower(*mac),
			LocalName:   localName,
			Connectable: true,
		}
		fmt.Printf("\nBalise non matchée par nom, tentative GATT directe sur -mac %s...\n", lastResult.Address)
	}

	if *testConnect && lastResult != nil && ctx.Err() == nil {
		if !*vcScan && *adapter != "" {
			if err := ble.InitAdapterWithID(*adapter); err != nil {
				fmt.Fprintf(os.Stderr, "Erreur ré-init adaptateur pour GATT: %v\n", err)
				os.Exit(1)
			}
			defer func() { _ = ble.CloseAdapter() }()
		}
		fmt.Printf("\n=== Test connexion GATT (sans clé) vers %s ===\n", lastResult.Address)
		connCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		start := time.Now()
		conn, err := ble.NewConnectionFromScanResult(connCtx, *vin, lastResult)
		elapsed := time.Since(start).Round(time.Millisecond)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ÉCHEC connexion GATT (%s) : %v\n", elapsed, err)
			os.Exit(1)
		}
		fmt.Printf("SUCCÈS connexion GATT + MTU en %s ! Fermeture immédiate du slot BLE.\n", elapsed)
		conn.Close()
	} else if *testConnect && lastResult == nil {
		fmt.Fprintln(os.Stderr, "\nImpossible de tester la connexion GATT : aucune balise reçue.")
		os.Exit(1)
	}
}

func initRawAdapter(adapter string) (goble.Device, error) {
	sp := cmd.LESetScanParameters{
		LEScanType:           1,      // Active scanning
		LEScanInterval:       0x0060, // 60ms
		LEScanWindow:         0x0030, // 30ms
		OwnAddressType:       0,      // Public
		ScanningFilterPolicy: 0,      // Accept all
	}
	opts := []goble.Option{
		goble.OptDialerTimeout(20 * time.Second),
		goble.OptListenerTimeout(20 * time.Second),
		goble.OptScanParams(sp),
	}
	if adapter != "" {
		if !strings.HasPrefix(adapter, "hci") {
			return nil, fmt.Errorf("adaptateur invalide %q", adapter)
		}
		id, err := strconv.Atoi(strings.TrimPrefix(adapter, "hci"))
		if err != nil || id < 0 || id > 15 {
			return nil, fmt.Errorf("adaptateur invalide %q", adapter)
		}
		opts = append(opts, goble.OptDeviceID(id))
	}
	dev, err := linux.NewDeviceWithName("ble-probe", opts...)
	if err != nil {
		return nil, err
	}
	rp := cmd.LESetScanParametersRP{}
	if err := dev.HCI.Send(&sp, &rp); err != nil {
		fmt.Fprintf(os.Stderr, "[WARN] LESetScanParameters erreur: %v (status=0x%02x)\n", err, rp.Status)
	} else {
		fmt.Printf("[INFO] LESetScanParameters OK (status=0x%02x, type=%d, interval=0x%04x, window=0x%04x, policy=%d)\n",
			rp.Status, sp.LEScanType, sp.LEScanInterval, sp.LEScanWindow, sp.ScanningFilterPolicy)
	}
	return dev, nil
}

func scanWithPolicy0(ctx context.Context, dev goble.Device, localName, targetMAC string, debug bool) (*ble.ScanResult, error) {
	ctx2, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan goble.Advertisement, 1)
	seenOther := 0
	err := dev.Scan(ctx2, true, func(a goble.Advertisement) {
		addr := strings.ToLower(a.Addr().String())
		isTargetMAC := targetMAC != "" && addr == targetMAC
		hasSR := false
		var rawData, rawSR []byte
		var evtType uint8
		if ha, ok := a.(*hci.Advertisement); ok {
			rawData = ha.Data()
			rawSR = ha.ScanResponse()
			evtType = ha.EventType()
			hasSR = len(rawSR) > 0
		}
		if debug && (isTargetMAC || hasSR || a.LocalName() != "" || seenOther < 5) {
			if !isTargetMAC && !hasSR && a.LocalName() == "" {
				seenOther++
			}
			fmt.Printf("  [DBG] addr=%s evt=0x%02x rssi=%d name=%q data=%x sr=%x conn=%v\n",
				addr, evtType, a.RSSI(), a.LocalName(), rawData, rawSR, a.Connectable())
		}
		if a.LocalName() != localName {
			return
		}
		select {
		case ch <- a:
			cancel()
		case <-ctx2.Done():
		}
	})
	if err != nil && ctx.Err() == nil && err != context.Canceled {
		return nil, err
	}
	select {
	case a := <-ch:
		return &ble.ScanResult{
			Address:     a.Addr().String(),
			LocalName:   a.LocalName(),
			RSSI:        int16(a.RSSI()),
			Connectable: a.Connectable(),
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func printSummary(samples []int16, timeouts int) {
	fmt.Printf("\n=== Résumé ===\n")
	fmt.Printf("Paquets reçus : %d | Timeouts : %d\n", len(samples), timeouts)
	if len(samples) == 0 {
		fmt.Println("Verdict : Aucune balise reçue. Vérifier le VIN, la portée ou l'adaptateur.")
		return
	}

	minRSSI, maxRSSI := samples[0], samples[0]
	var sum int64
	for _, r := range samples {
		if r < minRSSI {
			minRSSI = r
		}
		if r > maxRSSI {
			maxRSSI = r
		}
		sum += int64(r)
	}
	avgRSSI := float64(sum) / float64(len(samples))
	fmt.Printf("RSSI min/moy/max : %d / %.1f / %d dBm\n", minRSSI, avgRSSI, maxRSSI)

	switch {
	case avgRSSI > -70:
		fmt.Println("Verdict : EXCELLENT (> -70 dBm) — l'antenne interne devrait suffire.")
	case avgRSSI >= -85:
		fmt.Println("Verdict : CORRECT (-70 à -85 dBm) — utilisable, tester -connect pour confirmer la stabilité GATT.")
	default:
		fmt.Println("Verdict : FAIBLE (< -85 dBm) — risque de timeouts, un dongle USB déporté (hci1) est recommandé.")
	}
}
