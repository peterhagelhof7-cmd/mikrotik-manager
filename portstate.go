package main

// Ethernet-Port an/aus und PoE-Ausgang je Port (Detailseite → Ports).
//
// Läuft wie jede Änderung über doChange: Vorschau, Backup, Rückroll-Wächter, danach muss der
// erneute Plan „nichts zu tun“ ergeben. Gesperrt:
//   - der Uplink (Ausschalten oder PoE aus würde das Gerät vom Manager trennen bzw. das
//     Gerät oberhalb abschalten), auch wenn er nicht eindeutig erkennbar ist;
//   - Port an/aus am Router des Standorts: Das stellt der Router-Tab ein (Rolle „Aus“), sein
//     Ausrollen würde eine Änderung hier sonst überschreiben. PoE geht auch dort.
// PoE kennt nur „auto-on“ und „off“: forced-on speist auch Geräte ohne PoE und kann sie
// beschädigen – das bleibt eine bewusste Einstellung am Gerät.

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-routeros/routeros/v3"
)

// portSetState ist der Ist-Zustand eines Ports.
type portSetState struct {
	Port      string
	Disabled  bool
	PoE       string   // poe-out; "" = Port hat keinen PoE-Ausgang
	Neighbors []string // Geräte, die das Gerät an diesem Port sieht (Nachbarn)
}

func validPoEOut(s string) bool { return s == "" || s == "auto-on" || s == "off" }

// buildPortPlan: on = nil lässt den Port, poe = "" lässt PoE unverändert.
func buildPortPlan(st portSetState, on *bool, poe string) Plan {
	p := Plan{Action: "port"}
	n := q(st.Port)
	var apply, undo strings.Builder
	if on != nil && *on == st.Disabled {
		if *on {
			p.Steps = append(p.Steps, st.Port+" einschalten")
			apply.WriteString("/interface ethernet set [find name=" + n + "] disabled=no\n")
			undo.WriteString(try("/interface ethernet set [find name=" + n + "] disabled=yes"))
		} else {
			p.Steps = append(p.Steps, st.Port+" ausschalten (deaktivieren)")
			apply.WriteString("/interface ethernet set [find name=" + n + "] disabled=yes\n")
			undo.WriteString(try("/interface ethernet set [find name=" + n + "] disabled=no"))
		}
	}
	if poe != "" && poe != st.PoE {
		if poe == "off" {
			p.Steps = append(p.Steps, st.Port+": PoE-Ausgang aus (bisher "+st.PoE+")")
		} else {
			p.Steps = append(p.Steps, st.Port+": PoE-Ausgang an (auto-on, bisher "+st.PoE+")")
		}
		apply.WriteString("/interface ethernet poe set [find name=" + n + "] poe-out=" + poe + "\n")
		undo.WriteString(try("/interface ethernet poe set [find name=" + n + "] poe-out=" + st.PoE))
	}
	if len(p.Steps) == 0 {
		p.Noop = true
		p.Steps = []string{st.Port + " ist schon so eingestellt – nichts zu tun"}
		return p
	}
	off := (on != nil && !*on && !st.Disabled) || (poe == "off" && st.PoE != "off")
	if off && len(st.Neighbors) > 0 {
		p.Warn = append(p.Warn, "An "+st.Port+" hängt laut Nachbarliste: "+strings.Join(st.Neighbors, ", ")+". Das Gerät dahinter ist danach nicht mehr erreichbar"+
			map[bool]string{true: " bzw. ohne Strom.", false: "."}[poe == "off"])
	}
	if poe == "off" && st.PoE != "off" {
		p.Warn = append(p.Warn, "Ein über diesen Port versorgtes Gerät geht sofort aus.")
	}
	p.Apply, p.Undo = apply.String(), undo.String()
	return p
}

func (p *Poller) planPortState(ctx context.Context, cl *routeros.Client, id string, req ChangeReq) (Plan, error) {
	pl := Plan{Action: "port"}
	if req.Port == "" {
		return pl, fmt.Errorf("Port fehlt")
	}
	if !validPoEOut(req.PoEOut) {
		return pl, fmt.Errorf("PoE-Ausgang nur „auto-on“ oder „off“")
	}
	if req.PortOn == nil && req.PoEOut == "" {
		return pl, fmt.Errorf("nichts ausgewählt")
	}
	eth, err := printAll(ctx, cl, "/interface/ethernet/print", "?name="+req.Port, "=.proplist=name,disabled")
	if err != nil {
		return pl, err
	}
	if len(eth) == 0 {
		pl.Blocked = "Port " + req.Port + " gibt es auf dem Gerät nicht."
		return pl, nil
	}
	st := portSetState{Port: req.Port, Disabled: eth[0]["disabled"] == "true"}
	if l, err := printAll(ctx, cl, "/interface/ethernet/poe/print", "?name="+req.Port, "=.proplist=poe-out"); err == nil && len(l) > 0 {
		st.PoE = l[0]["poe-out"]
	}
	if req.PoEOut != "" && st.PoE == "" {
		pl.Blocked = req.Port + " hat keinen PoE-Ausgang."
		return pl, nil
	}
	if req.PortOn != nil {
		if _, isRouter, err := p.SiteVLANs(id); err == nil && isRouter {
			pl.Blocked = "Die Ports des Routers werden im Tab Router ein- und ausgeschaltet (Rolle „Aus“)."
			return pl, nil
		}
	}
	topo := readTopo(ctx, cl)
	for _, nb := range topo.Neighbors {
		if ifs := strings.Split(nb["interface"], ","); contains(ifs, req.Port) {
			name := nb["identity"]
			if name == "" {
				name = nb["mac-address"]
			}
			if name != "" && !contains(st.Neighbors, name) {
				st.Neighbors = append(st.Neighbors, name)
			}
		}
	}
	turnsOff := (req.PortOn != nil && !*req.PortOn && !st.Disabled) || (req.PoEOut == "off" && st.PoE != "off")
	if turnsOff {
		up, ok := uplinkPorts(topo)
		if !ok {
			pl.Blocked = "Der Uplink dieses Geräts ist nicht eindeutig erkennbar. Ohne ihn wäre das Abschalten nicht sicher."
			return pl, nil
		}
		if contains(up, req.Port) {
			pl.Blocked = req.Port + " ist der Uplink dieses Geräts. Abschalten würde es vom Netz trennen."
			return pl, nil
		}
	}
	return buildPortPlan(st, req.PortOn, req.PoEOut), nil
}
