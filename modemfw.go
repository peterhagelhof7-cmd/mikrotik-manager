package main

// Firmware des LTE-Modems (/interface lte firmware-upgrade).
//
// Das ist ein eigener Update-Weg neben RouterOS und RouterBOARD-Firmware: Das Gerät fragt
// dafür bei MikroTik nach, deshalb liest der Manager nur einmal am Tag (und auf Knopfdruck).
// Der Befehl ist kein print – er kann streamen, daher wird die Antwort per Listen gelesen und
// abgebrochen, sobald installiert und verfügbar bekannt sind. Die Feldnamen unterscheiden sich
// je nach Modem; was das Gerät liefert, steht zusätzlich roh in Raw.
//
// Aktualisieren läuft als Job: Backup, dann der Upgrade-Befehl per /execute (läuft auf dem
// Gerät weiter, auch wenn LTE und damit die Verbindung zum Manager wegfällt), danach warten,
// bis das Modem die neue Version meldet.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-routeros/routeros/v3"
)

const (
	modemCheckEvery = 24 * time.Hour
	modemRetryAfter = time.Hour // nach einem Fehler früher erneut versuchen
	modemReadTime   = 60 * time.Second
	modemUpgradeMax = 25 * time.Minute
)

// ModemFW ist der Firmware-Stand eines LTE-Modems.
type ModemFW struct {
	Iface     string            `json:"iface"`
	Installed string            `json:"installed,omitempty"`
	Latest    string            `json:"latest,omitempty"`
	Status    string            `json:"status,omitempty"`
	Raw       map[string]string `json:"raw,omitempty"`
	Err       string            `json:"error,omitempty"`
}

// Outdated: Es gibt eine andere als die installierte Version.
func (m ModemFW) Outdated() bool {
	return m.Err == "" && m.Installed != "" && m.Latest != "" && m.Installed != m.Latest
}

var (
	modemInstalledKeys = []string{"installed", "installed-firmware", "current", "current-firmware", "firmware"}
	modemLatestKeys    = []string{"latest", "latest-firmware", "available", "available-firmware", "new-firmware"}
)

func pickField(m map[string]string, keys []string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}

// modemFromRaw wertet die gesammelten Felder aus.
func modemFromRaw(iface string, raw map[string]string) ModemFW {
	m := ModemFW{Iface: iface, Raw: raw}
	m.Installed = pickField(raw, modemInstalledKeys)
	m.Latest = pickField(raw, modemLatestKeys)
	m.Status = strings.TrimSpace(raw["status"])
	if m.Installed == "" {
		m.Err = "Modem meldet keine installierte Version"
		if len(raw) == 0 {
			m.Err = "keine Antwort vom Modem"
		}
	}
	return m
}

// readModemFW liest den Stand eines Modems. cl wird dabei in den Async-Modus versetzt und
// bei Zeitablauf von der Bibliothek getrennt – nur mit einer eigenen Verbindung aufrufen.
//
// Wie die Schnittstelle über die API heißt, ist bei diesem Befehl nicht einheitlich
// (Chateau LTE18 mit EG18-EA, RouterOS 7: „unknown parameter numbers“). Daher nacheinander
// .id, interface und numbers – bis das Gerät die Angabe annimmt.
func readModemFW(ctx context.Context, cl *routeros.Client, iface string) ModemFW {
	ctx, cancel := context.WithTimeout(ctx, modemReadTime)
	defer cancel()
	var args []string
	if r, err := cl.RunContext(ctx, "/interface/lte/print", "?name="+iface, "=.proplist=.id"); err == nil && len(r.Re) > 0 && r.Re[0].Map[".id"] != "" {
		args = append(args, "=.id="+r.Re[0].Map[".id"])
	}
	args = append(args, "=interface="+iface, "=numbers="+iface)
	var m ModemFW
	for _, a := range args {
		m = listenModemFW(ctx, cl, iface, a)
		if !strings.Contains(m.Err, "unknown parameter") {
			return m
		}
	}
	return m
}

func listenModemFW(ctx context.Context, cl *routeros.Client, iface, arg string) ModemFW {
	l, err := cl.ListenArgsContext(ctx, []string{"/interface/lte/firmware-upgrade", arg})
	if err != nil {
		return ModemFW{Iface: iface, Err: err.Error()}
	}
	raw := map[string]string{}
	for {
		select {
		case s, ok := <-l.Chan():
			if !ok {
				m := modemFromRaw(iface, raw)
				if e := l.Err(); e != nil && m.Installed == "" {
					m.Err = e.Error()
				}
				return m
			}
			for k, v := range s.Map {
				if !strings.HasPrefix(k, ".") {
					raw[k] = v
				}
			}
			if pickField(raw, modemInstalledKeys) != "" && pickField(raw, modemLatestKeys) != "" {
				cctx, cc := context.WithTimeout(context.Background(), 5*time.Second)
				l.CancelContext(cctx)
				cc()
				return modemFromRaw(iface, raw)
			}
		case <-ctx.Done():
			m := modemFromRaw(iface, raw)
			if m.Installed == "" {
				m.Err = "keine Antwort vom Modem innerhalb von " + modemReadTime.String()
			}
			return m
		}
	}
}

// readModems liest alle LTE-Modems des Geräts, je mit eigener Verbindung.
func (p *Poller) readModems(ctx context.Context, id string, ltes []string) ([]ModemFW, error) {
	var out []ModemFW
	for _, n := range ltes {
		cl, err := p.session(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, readModemFW(ctx, cl, n))
		cl.Close()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Iface < out[j].Iface })
	return out, nil
}

// CheckModems liest jetzt und speichert das Ergebnis am Gerät.
func (p *Poller) CheckModems(ctx context.Context, id string) ([]ModemFW, error) {
	d, ok := p.st.Get(id)
	if !ok {
		return nil, fmt.Errorf("Gerät unbekannt")
	}
	if len(d.LTE) == 0 {
		return nil, fmt.Errorf("Gerät hat keine LTE-Schnittstelle")
	}
	l, err := p.readModems(ctx, id, d.LTE)
	if err != nil {
		p.st.Update(id, func(x *Device) { x.ModemAt = time.Now().Add(modemRetryAfter - modemCheckEvery) })
		return nil, err
	}
	at := time.Now()
	for _, m := range l {
		if m.Err != "" {
			at = at.Add(modemRetryAfter - modemCheckEvery)
			break
		}
	}
	p.st.Update(id, func(x *Device) { x.Modem, x.ModemAt = l, at })
	return l, nil
}

// modemDue: Steht die tägliche Prüfung an?
func modemDue(d Device, now time.Time) bool {
	return len(d.LTE) > 0 && now.Sub(d.ModemAt) >= modemCheckEvery
}

// modemRetried: Geräte, deren fehlerhafter Stand seit dem Programmstart schon neu gelesen wurde.
var modemRetried sync.Map

// modemDueNow: wie modemDue; zusätzlich einmal nach dem Programmstart, wenn der gespeicherte
// Stand ein Fehler ist – ein neuer Manager-Stand kann ihn behoben haben.
func modemDueNow(id string, d Device, now time.Time) bool {
	if modemDue(d, now) {
		return true
	}
	if len(d.LTE) == 0 || !modemHasErr(d.Modem) {
		return false
	}
	_, done := modemRetried.LoadOrStore(id, true)
	return !done
}

func modemHasErr(l []ModemFW) bool {
	for _, m := range l {
		if m.Err != "" {
			return true
		}
	}
	return false
}

// --- Aktualisieren ---

func (p *Poller) StartModemUpgrade(id string) []Result {
	return p.startJobs(p.ctx, []string{id}, "modemfw", p.doModemUpgrade)
}

func modemUpgradeScript(iface string) string {
	return "/interface lte firmware-upgrade " + q(iface) + " upgrade=yes"
}

func (p *Poller) doModemUpgrade(ctx context.Context, id string, x *Job) error {
	d, _ := p.st.Get(id)
	name := d.Identity
	if len(d.LTE) == 0 {
		return fmt.Errorf("Gerät hat keine LTE-Schnittstelle")
	}
	p.jobs.step(x, name, "lese Modem-Firmware …")
	l, err := p.readModems(ctx, id, d.LTE)
	if err != nil {
		return err
	}
	p.st.Update(id, func(y *Device) { y.Modem, y.ModemAt = l, time.Now() })
	var todo []ModemFW
	for _, m := range l {
		switch {
		case m.Err != "":
			return fmt.Errorf("%s: %s", m.Iface, m.Err)
		case m.Latest == "":
			p.jobs.step(x, name, "%s: Modem-Firmware %s, verfügbare Version unbekannt (Update-Server nicht erreichbar?)", m.Iface, m.Installed)
		case m.Outdated():
			todo = append(todo, m)
		default:
			p.jobs.step(x, name, "%s: Modem-Firmware %s ist aktuell", m.Iface, m.Installed)
		}
	}
	if len(todo) == 0 {
		p.jobs.step(x, name, "Modem-Firmware aktuell – nichts zu tun")
		return nil
	}

	cl, err := p.session(ctx, id)
	if err != nil {
		return err
	}
	p.jobs.step(x, name, "erstelle Backup und lade es auf den Manager …")
	bk, err := p.BackupToManager(ctx, id, cl, "vor-modem-update")
	if err != nil {
		cl.Close()
		return fmt.Errorf("Backup: %w – Modem-Update abgebrochen, nichts geändert", err)
	}
	p.jobs.step(x, name, "Backup auf dem Manager gespeichert: %s", bk)
	cl.Close()

	for _, m := range todo {
		if err := p.upgradeModem(ctx, id, name, m, x); err != nil {
			return err
		}
	}
	p.jobs.step(x, name, "fertig: Modem-Firmware aktualisiert")
	return nil
}

// upgradeModem startet das Update eines Modems und wartet auf die neue Version.
func (p *Poller) upgradeModem(ctx context.Context, id, name string, m ModemFW, x *Job) error {
	cl, err := p.session(ctx, id)
	if err != nil {
		return err
	}
	p.jobs.step(x, name, "%s: Modem-Firmware %s → %s – Download und Flashen dauern einige Minuten, LTE ist solange weg …", m.Iface, m.Installed, m.Latest)
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = cl.RunContext(rctx, "/execute", "=script="+modemUpgradeScript(m.Iface))
	cancel()
	cl.Close()
	if err != nil {
		return fmt.Errorf("%s: Update nicht gestartet: %w", m.Iface, err)
	}
	deadline := time.Now().Add(modemUpgradeMax)
	wait := 90 * time.Second // erst Download und Flashen anlaufen lassen
	last := ""
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = 30 * time.Second
		if time.Now().After(deadline) {
			if last == "" {
				last = "Gerät nicht erreichbar"
			}
			return fmt.Errorf("%s: nach %s keine neue Modem-Firmware (zuletzt: %s)", m.Iface, modemUpgradeMax, last)
		}
		cl, err := p.session(ctx, id)
		if err != nil {
			last = "Gerät nicht erreichbar"
			p.jobs.step(x, name, "%s: warte auf das Gerät …", m.Iface)
			continue
		}
		now := readModemFW(ctx, cl, m.Iface)
		cl.Close()
		switch {
		case now.Installed == m.Latest:
			p.jobs.step(x, name, "%s: Modem-Firmware %s läuft", m.Iface, now.Installed)
			p.st.Update(id, func(y *Device) {
				for i := range y.Modem {
					if y.Modem[i].Iface == now.Iface {
						y.Modem[i] = now
					}
				}
			})
			return nil
		case now.Installed != "":
			last = "installiert " + now.Installed
		case now.Status != "":
			last = now.Status
		default:
			last = now.Err
		}
		p.jobs.step(x, name, "%s: Update läuft (%s) …", m.Iface, last)
	}
}

// --- Web ---

func (w *web) modemCheck(rw http.ResponseWriter, r *http.Request) {
	l, err := w.pl.CheckModems(r.Context(), r.PathValue("id"))
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(rw, map[string]any{"modem": l})
}

func (w *web) modemUpgrade(rw http.ResponseWriter, r *http.Request) {
	// kein Inhalt nötig; Body nur begrenzen
	json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1024)).Decode(&struct{}{})
	res := w.pl.StartModemUpgrade(r.PathValue("id"))
	if len(res) == 0 {
		res = []Result{{ID: r.PathValue("id"), Msg: "Gerät unbekannt"}}
	}
	writeJSON(rw, res[0])
}
