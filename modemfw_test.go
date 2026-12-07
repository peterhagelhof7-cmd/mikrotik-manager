package main

import (
	"testing"
	"time"
)

func TestModemFromRaw(t *testing.T) {
	// Feldnamen wie in der RouterOS-Doku (installed/latest)
	m := modemFromRaw("lte1", map[string]string{"installed": "R11e-LTE6_V039", "latest": "R11e-LTE6_V041", "status": "ready"})
	if m.Installed != "R11e-LTE6_V039" || m.Latest != "R11e-LTE6_V041" || m.Status != "ready" || !m.Outdated() || m.Err != "" {
		t.Fatalf("%+v", m)
	}
	// andere Feldnamen, aktuell
	m = modemFromRaw("lte1", map[string]string{"current-firmware": "X_1", "latest-firmware": "X_1"})
	if m.Outdated() || m.Installed != "X_1" {
		t.Fatalf("%+v", m)
	}
	// verfügbar unbekannt (Update-Server nicht erreichbar): nicht veraltet, kein Fehler
	m = modemFromRaw("lte1", map[string]string{"installed": "X_1"})
	if m.Outdated() || m.Err != "" || m.Latest != "" {
		t.Fatalf("%+v", m)
	}
	// nichts Verwertbares: Fehler, Rohfelder bleiben zur Ansicht
	m = modemFromRaw("lte1", map[string]string{"foo": "bar"})
	if m.Err == "" || m.Outdated() || m.Raw["foo"] != "bar" {
		t.Fatalf("%+v", m)
	}
	if m := modemFromRaw("lte1", map[string]string{}); m.Err != "keine Antwort vom Modem" {
		t.Fatalf("%+v", m)
	}
}

func TestModemDue(t *testing.T) {
	now := time.Now()
	if modemDue(Device{}, now) {
		t.Error("ohne LTE fällig")
	}
	d := Device{LTE: []string{"lte1"}}
	if !modemDue(d, now) {
		t.Error("nie geprüft muss fällig sein")
	}
	d.ModemAt = now.Add(-2 * time.Hour)
	if modemDue(d, now) {
		t.Error("vor 2 h geprüft ist nicht fällig")
	}
	// nach einem Fehler vorverlegt: nach modemRetryAfter wieder fällig
	d.ModemAt = now.Add(modemRetryAfter - modemCheckEvery)
	if modemDue(d, now) || !modemDue(d, now.Add(modemRetryAfter)) {
		t.Error("Wiederholung nach Fehler stimmt nicht")
	}
}

func TestModemUpgradeScript(t *testing.T) {
	if s := modemUpgradeScript("lte1"); s != `/interface lte firmware-upgrade "lte1" upgrade=yes` {
		t.Fatal(s)
	}
}

func TestModemDueNowRetriesErrorOnce(t *testing.T) {
	now := time.Now()
	d := Device{LTE: []string{"lte1"}, ModemAt: now, Modem: []ModemFW{{Iface: "lte1", Err: "unknown parameter numbers"}}}
	if !modemDueNow("retry-test", d, now) {
		t.Fatal("Fehlerstand muss nach dem Start einmal fällig sein")
	}
	if modemDueNow("retry-test", d, now) {
		t.Fatal("nur einmal je Programmstart")
	}
	ok := Device{LTE: []string{"lte1"}, ModemAt: now, Modem: []ModemFW{{Iface: "lte1", Installed: "A", Latest: "A"}}}
	if modemDueNow("retry-ok", ok, now) {
		t.Fatal("ohne Fehler nicht vorzeitig fällig")
	}
}
