package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-routeros/routeros/v3"
)

// --- Update-Läufe in Wellen ---
// Updates laufen nacheinander. Ein Testgerät (AutoUpdate.Canary) kommt zuerst. Schlägt ein
// Update fehl, NACHDEM die Installation begonnen hat (Gerät kommt nicht zurück, läuft danach
// mit der alten Version, Firmware nicht übernommen), hält der Lauf an: Die übrigen Geräte
// bleiben unberührt, ihr Job endet mit „nicht ausgeführt“. Fehler davor (Gerät nicht
// erreichbar, Update-Server nicht erreichbar, Backup fehlgeschlagen) betreffen nur dieses
// Gerät – sonst blockierte ein einzelnes ausgeschaltetes Gerät jede Nacht alle anderen.

// updateBroke markiert einen Fehler nach Beginn der Installation.
type updateBroke struct{ err error }

func (e updateBroke) Error() string { return e.err.Error() }
func (e updateBroke) Unwrap() error { return e.err }

// broke markiert err als „nach Beginn der Installation“ (nil bleibt nil).
func broke(err error) error {
	if err == nil {
		return nil
	}
	return updateBroke{err}
}

// haltsUpdates: hält dieser Fehler den Update-Lauf an?
func haltsUpdates(err error) bool {
	var b updateBroke
	return errors.As(err, &b)
}

// haltedErr ist der Grund für Geräte, die nach einem Anhalten nicht mehr drankommen.
func haltedErr(after string) error {
	return fmt.Errorf("nicht ausgeführt – Update-Lauf angehalten, weil das Update an %s fehlschlug (Gerät prüfen, dann erneut starten)", after)
}

// canaryFirst stellt das Testgerät an den Anfang (sonst bleibt die Reihenfolge).
func canaryFirst(ids []string, canary string) []string {
	if canary == "" {
		return ids
	}
	out := make([]string, 0, len(ids))
	found := false
	for _, id := range ids {
		if id == canary {
			found = true
			continue
		}
		out = append(out, id)
	}
	if !found {
		return ids
	}
	return append([]string{canary}, out...)
}

// --- Geräte-Identität ---
// Vor jedem Lesen oder Schreiben in einem Job prüft der Manager, dass unter der gespeicherten
// Adresse wirklich dieses Gerät antwortet (Software-ID bzw. bei CHR die System-ID). Nach einem
// DHCP-Tausch, einer RMA oder einer Neuinstallation könnte sonst eine Änderung, ein Update oder
// ein Rückspielen das falsche Gerät treffen.

// errOtherDevice: unter der Adresse antwortet ein anderes Gerät.
type errOtherDevice struct{ ip, want, got string }

func (e errOtherDevice) Error() string {
	return fmt.Sprintf("unter %s antwortet ein anderes Gerät (Software-ID %s statt %s) – nichts ausgeführt; Adresse prüfen oder das Gerät neu suchen lassen", e.ip, e.got, e.want)
}

// sameDevice prüft die Lizenzzeile gegen die erwartete ID. Leere erwartete ID = keine Prüfung
// (Geräte aus der Zeit vor der Software-ID).
func sameDevice(lic map[string]string, want string) bool {
	return want == "" || lic["software-id"] == want || lic["system-id"] == want
}

// checkIdentity liest /system/license und vergleicht mit der erwarteten ID.
func checkIdentity(ctx context.Context, cl *routeros.Client, ip, want string) error {
	if want == "" {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	l, err := printAll(rctx, cl, "/system/license/print")
	if err != nil {
		return fmt.Errorf("Geräte-Identität nicht lesbar: %w", err)
	}
	if len(l) == 0 {
		return fmt.Errorf("Geräte-Identität nicht lesbar: leere Antwort")
	}
	if !sameDevice(l[0], want) {
		got := l[0]["software-id"]
		if got == "" {
			got = l[0]["system-id"]
		}
		return errOtherDevice{ip: ip, want: want, got: got}
	}
	return nil
}
