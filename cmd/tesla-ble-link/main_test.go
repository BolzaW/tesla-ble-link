package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/teslamotors/vehicle-command/pkg/protocol"
)

func TestGenerateKeyPairAndLoadWithVehicleCommand(t *testing.T) {
	dir := t.TempDir()
	privPath := filepath.Join(dir, "keys", "private.pem")
	pubPath := filepath.Join(dir, "keys", "public.pem")

	if err := generateKeyPair(privPath, pubPath, false); err != nil {
		t.Fatalf("generateKeyPair() failed: %v", err)
	}

	info, err := os.Stat(privPath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("expected private key perm 0600, got %04o", perm)
	}

	if _, err := protocol.LoadPrivateKey(privPath); err != nil {
		t.Fatalf("vehicle-command LoadPrivateKey() failed: %v", err)
	}
	if _, err := protocol.LoadPublicKey(pubPath); err != nil {
		t.Fatalf("vehicle-command LoadPublicKey(public.pem) failed: %v", err)
	}
	if _, err := protocol.LoadPublicKey(privPath); err != nil {
		t.Fatalf("vehicle-command LoadPublicKey(private.pem) failed: %v", err)
	}

	// Must refuse overwrite without -force.
	if err := generateKeyPair(privPath, pubPath, false); err == nil {
		t.Fatal("expected error when overwriting existing key without force")
	}
	// Must allow overwrite with -force.
	if err := generateKeyPair(privPath, pubPath, true); err != nil {
		t.Fatalf("expected force overwrite to succeed, got: %v", err)
	}
}

func TestCLIVersionAndHelp(t *testing.T) {
	var out, errBuf bytes.Buffer
	if err := run([]string{"version"}, &out, &errBuf); err != nil {
		t.Fatalf("run(version) failed: %v", err)
	}
	if !strings.Contains(out.String(), "tesla-ble-link") {
		t.Errorf("unexpected version output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if err := run([]string{"help"}, &out, &errBuf); err != nil {
		t.Fatalf("run(help) failed: %v", err)
	}
	if !strings.Contains(out.String(), "keygen") || !strings.Contains(out.String(), "pair") || !strings.Contains(out.String(), "status") || !strings.Contains(out.String(), "serve") {
		t.Errorf("help output missing subcommands: %q", out.String())
	}
}

func TestParseKeyRole(t *testing.T) {
	for _, valid := range []string{"owner", "DRIVER", "charging_manager"} {
		if _, err := parseKeyRole(valid); err != nil {
			t.Errorf("parseKeyRole(%q) unexpected error: %v", valid, err)
		}
	}
	if _, err := parseKeyRole("admin"); err == nil {
		t.Error("expected error for invalid role")
	}
}
