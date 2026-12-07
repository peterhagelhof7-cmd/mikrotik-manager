package main

import (
	"strings"
	"testing"
)

func boolp(b bool) *bool { return &b }

func TestPortPlanDisable(t *testing.T) {
	st := portSetState{Port: "ether3", PoE: "auto-on", Neighbors: []string{"AP-Flur"}}
	p := buildPortPlan(st, boolp(false), "")
	if p.Noop || p.Blocked != "" {
		t.Fatalf("%+v", p)
	}
	if !strings.Contains(p.Apply, `/interface ethernet set [find name="ether3"] disabled=yes`) || strings.Contains(p.Apply, "poe") {
		t.Fatal(p.Apply)
	}
	if !strings.Contains(p.Undo, "disabled=no") {
		t.Fatal(p.Undo)
	}
	if !strings.Contains(strings.Join(p.Warn, "\n"), "AP-Flur") {
		t.Fatalf("Nachbar-Warnung fehlt: %v", p.Warn)
	}
	// schon aus → nichts zu tun (Prüfung nach dem Ausführen)
	st.Disabled = true
	if p := buildPortPlan(st, boolp(false), ""); !p.Noop {
		t.Fatalf("%+v", p)
	}
	// wieder einschalten: keine Warnung
	if p := buildPortPlan(st, boolp(true), ""); p.Noop || !strings.Contains(p.Apply, "disabled=no") || len(p.Warn) != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestPortPlanPoE(t *testing.T) {
	st := portSetState{Port: "ether2", PoE: "forced-on"}
	p := buildPortPlan(st, nil, "off")
	if p.Noop || !strings.Contains(p.Apply, `/interface ethernet poe set [find name="ether2"] poe-out=off`) {
		t.Fatalf("%+v", p)
	}
	// Rückweg stellt den alten Wert her, auch forced-on
	if !strings.Contains(p.Undo, "poe-out=forced-on") {
		t.Fatal(p.Undo)
	}
	if !strings.Contains(strings.Join(p.Warn, "\n"), "versorgtes Gerät") {
		t.Fatal(p.Warn)
	}
	st.PoE = "off"
	if p := buildPortPlan(st, nil, "off"); !p.Noop {
		t.Fatal("PoE schon aus")
	}
	if p := buildPortPlan(st, nil, "auto-on"); p.Noop || !strings.Contains(p.Apply, "poe-out=auto-on") {
		t.Fatalf("%+v", p)
	}
	// beides in einem Schritt
	st = portSetState{Port: "ether4", PoE: "auto-on"}
	p = buildPortPlan(st, boolp(false), "off")
	if len(p.Steps) != 2 || !strings.Contains(p.Apply, "disabled=yes") || !strings.Contains(p.Apply, "poe-out=off") {
		t.Fatalf("%+v", p)
	}
}

func TestValidPoEOut(t *testing.T) {
	for s, want := range map[string]bool{"": true, "auto-on": true, "off": true, "forced-on": false, "x": false} {
		if validPoEOut(s) != want {
			t.Errorf("%q", s)
		}
	}
}
