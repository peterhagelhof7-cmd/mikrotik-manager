package main

import (
	"strings"
	"testing"
)

// WWAN-Detailseite: Eine ausgerollte, im Manager gelöschte PIN wird auch am Gerät entfernt.
func TestWwanPinClear(t *testing.T) {
	c := WwanCfg{Prefix: "192.168.50"}
	applied := map[string]string{"lte1": pinHash("DEV1", "1234")}
	p := planWwanState(wwanDone(), "DEV1", c, map[string]string{}, applied)
	if p.Noop || !strings.Contains(strings.Join(p.Steps, "\n"), "SIM-PIN für lte1 am Gerät entfernen") {
		t.Fatalf("Entfernen fehlt: %+v", p.Steps)
	}
	if !strings.Contains(p.Apply, `/interface lte set [find name="lte1"] pin=""`) {
		t.Fatal(p.Apply)
	}
	if len(p.Warn) == 0 || !strings.Contains(strings.Join(p.Warn, "\n"), "PIN-Abfrage der SIM") {
		t.Fatalf("Warnung fehlt: %v", p.Warn)
	}
	if _, ok := p.wwanPins["lte1"]; ok {
		t.Fatal("nach dem Ausrollen muss der Hash weg sein")
	}
	// Nach dem Ausrollen (kein Hash mehr): nichts zu tun, kein pin="" mehr
	if p := planWwanState(wwanDone(), "DEV1", c, map[string]string{}, map[string]string{}); !p.Noop {
		t.Fatalf("Noop erwartet: %+v", p.Steps)
	}
	// Nie ausgerollt → am Gerät nichts anfassen (PIN evtl. von Hand gesetzt)
	if p := planWwanState(wwanDevice(), "DEV1", c, map[string]string{}, nil); strings.Contains(p.Apply, "pin=") {
		t.Fatal("pin ohne Anlass angefasst")
	}
}

// Router-Tab: "-" löscht die PIN, ClearPin bleibt, bis eine neue PIN kommt.
func TestRouterPinClear(t *testing.T) {
	dir := t.TempDir()
	v, err := openVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := newPoller(Config{DataDir: dir}, newStore(dir), v)
	c := RouterCfg{Device: "x", Ports: []RouterPort{{Name: "lte1", Role: "wan", Type: "wwan", Secret: "1234"}, {Name: "ether2", Role: "access"}},
		Nets: []RouterNet{{Address: "192.168.10.1/24", VLAN: 1}}}
	if _, err := p.SaveRouter("k", c); err != nil {
		t.Fatal(err)
	}
	p.routerApplied("k")
	c.Ports[0].Secret = "-"
	got, err := p.SaveRouter("k", c)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ports[0].SecretSet || !got.Ports[0].ClearPin || !got.Pending || got.Ports[0].Secret != "" {
		t.Fatalf("%+v", got)
	}
	if _, ok := v.Get(routerSecretKey("k", "lte1")); ok {
		t.Fatal("PIN noch im Tresor")
	}
	// Erneut speichern ohne Eingabe: ClearPin bleibt (die Oberfläche schickt es nicht mit)
	c.Ports[0].Secret = ""
	if got, _ := p.SaveRouter("k", c); !got.Ports[0].ClearPin {
		t.Fatal("ClearPin verloren")
	}
	// Skript und Vorschau
	cfg := p.Router("k")
	if s := routerScript(cfg, nil, "bridge"); !strings.Contains(s, `/interface lte set [find name="lte1"] pin=""`) {
		t.Fatal(s)
	}
	if s := strings.Join(routerSteps(cfg), "\n"); !strings.Contains(s, "SIM-PIN am Gerät entfernen") {
		t.Fatal(s)
	}
	// Meldet das Modem danach "PIN required": klarer Hinweis
	if l := routerLteProblems(cfg, nil, map[string]string{}, map[string]string{}, map[string]map[string]string{"lte1": {"pin-status": "sim pin required"}}); len(l) != 1 || !strings.Contains(l[0], "verlangt noch eine PIN") {
		t.Fatal(l)
	}
	// Neue PIN: ClearPin weg, Skript setzt die neue
	c.Ports[0].Secret = "5678"
	if got, _ := p.SaveRouter("k", c); got.Ports[0].ClearPin || !got.Ports[0].SecretSet {
		t.Fatalf("%+v", got.Ports[0])
	}
	// Ohne ClearPin und ohne PIN: pin wird nicht angefasst
	var b strings.Builder
	routerWanScript(&b, RouterPort{Name: "lte1", Role: "wan", Type: "wwan"}, "", 1)
	if strings.Contains(b.String(), "pin=") {
		t.Fatal(b.String())
	}
	// Löschen nur für WWAN
	bad := RouterCfg{Device: "x", Ports: []RouterPort{{Name: "ether1", Role: "wan", Type: "pppoe", User: "u", Secret: "-"}, {Name: "ether2", Role: "access"}},
		Nets: []RouterNet{{Address: "192.168.10.1/24", VLAN: 1}}}
	if _, err := p.SaveRouter("k2", bad); err == nil {
		t.Fatal("PPPoE-Löschen angenommen")
	}
}
