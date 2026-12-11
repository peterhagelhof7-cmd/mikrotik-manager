package main

import (
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-routeros/routeros/v3"
	"github.com/go-routeros/routeros/v3/proto"
)

// scriptDevice spielt /system/script eines Geräts über die echte RouterOS-API-Kodierung nach.
type scriptDevice struct {
	mu        *sync.Mutex
	scripts   map[string]string // .id → name
	files     map[string]string // .id → name (/file)
	failRm    bool              // remove antwortet mit !trap, löscht aber trotzdem (verlorene Antwort)
	keepRm    bool              // remove antwortet ok, löscht aber nicht
	printFail int               // ab dem n-ten print (1-basiert) mit !trap antworten; 0 = nie
	prints    int
}

func newScriptDevice(t *testing.T, d *scriptDevice) *routeros.Client {
	t.Helper()
	if d.mu == nil {
		d.mu = &sync.Mutex{}
	}
	srv, cli := net.Pipe()
	go func() {
		r, w := proto.NewReader(srv), proto.NewWriter(srv)
		send := func(words ...string) {
			w.BeginSentence()
			for _, x := range words {
				w.WriteWord(x)
			}
			w.EndSentence()
		}
		for {
			s, err := r.ReadSentence()
			if err != nil {
				return
			}
			d.mu.Lock()
			switch s.Word {
			case "/system/script/print":
				d.prints++
				if d.printFail > 0 && d.prints >= d.printFail {
					send("!trap", "=message=timeout")
					send("!done")
					break
				}
				for id, n := range d.scripts {
					send("!re", "=.id="+id, "=name="+n)
				}
				send("!done")
			case "/file/print":
				for id, n := range d.files {
					send("!re", "=.id="+id, "=name="+n, "=type=backup")
				}
				send("!done")
			case "/file/remove":
				delete(d.files, s.Map["numbers"])
				send("!done")
			case "/system/script/remove":
				id := s.Map[".id"]
				if !d.keepRm {
					delete(d.scripts, id)
				}
				if d.failRm {
					send("!trap", "=message=lost")
				}
				send("!done")
			default:
				send("!trap", "=message=unexpected "+s.Word)
				send("!done")
			}
			d.mu.Unlock()
		}
	}()
	cl, err := routeros.NewClient(cli)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close(); srv.Close() })
	return cl
}

func TestConfirmScripts(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		dev     scriptDevice
		wantErr string // "" = bestätigt
		gone    bool   // Merker danach weg
	}{
		{"normal", scriptDevice{scripts: map[string]string{"*1": "mm-undo-120000", "*2": "fremd"}}, "", true},
		{"Wächter war schneller", scriptDevice{scripts: map[string]string{"*2": "fremd"}}, "bereits wiederhergestellt", true},
		{"Antwort verloren, aber gelöscht", scriptDevice{scripts: map[string]string{"*1": "mm-undo-120000"}, failRm: true}, "", true},
		{"Löschen ohne Wirkung", scriptDevice{scripts: map[string]string{"*1": "mm-undo-120000"}, keepRm: true}, "Wächter rollt zurück", false},
		{"Nachlesen scheitert", scriptDevice{scripts: map[string]string{"*1": "mm-undo-120000"}, printFail: 2}, "nicht nachprüfbar", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := c.dev
			hadFremd := d.scripts["*2"] == "fremd"
			err := confirmScripts(ctx, newScriptDevice(t, &d), "120000")
			if c.wantErr == "" && err != nil {
				t.Fatalf("Fehler %v, erwartet bestätigt", err)
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("Fehler %v, erwartet %q", err, c.wantErr)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if got := hasScriptMap(d.scripts, "mm-undo-120000"); got == c.gone {
				t.Fatalf("Merker vorhanden=%v", got)
			}
			if !hasScriptMap(d.scripts, "fremd") && hadFremd {
				t.Fatal("fremdes Skript gelöscht")
			}
		})
	}
}

func hasScriptMap(m map[string]string, name string) bool {
	for _, n := range m {
		if n == name {
			return true
		}
	}
	return false
}

func TestGuardClock(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	now := t0
	g := newGuardClock(func() time.Time { return now })
	if g.fires != t0.Add(rollbackAfter) {
		t.Fatal(g.fires)
	}
	// Frisch angelegt: volle 3 min zum Neuverbinden, bestätigen und sofort zurückrollen erlaubt.
	if g.budget(3*time.Minute) != 3*time.Minute || !g.allows(undoMargin) || !g.allows(confirmMargin) {
		t.Fatal("frischer Wächter")
	}
	// Nach 3 min Ausführen: Neuverbinden nur noch bis 30 s vor dem Wächter.
	now = t0.Add(3 * time.Minute)
	if b := g.budget(3 * time.Minute); b != 90*time.Second {
		t.Fatalf("budget %v", b)
	}
	// 4 min: bestätigen ja, sofortiges Zurückrollen (braucht bis zu 1 min) nicht mehr.
	now = t0.Add(4 * time.Minute)
	if !g.allows(confirmMargin) || g.allows(undoMargin) {
		t.Fatal("4 min")
	}
	// 20 s vor dem Wächter: nichts mehr, Neuverbinden hat kein Budget.
	now = t0.Add(rollbackAfter - 20*time.Second)
	if g.allows(confirmMargin) || g.budget(3*time.Minute) > 0 {
		t.Fatal("20 s vorher")
	}
	if e := g.tooLate("die Prüfung").Error(); !strings.Contains(e, "12:05:00") || !strings.HasPrefix(e, "nicht bestätigt") {
		t.Fatal(e)
	}
}

// Der Ablauf in doChange muss die Frist an allen Stellen prüfen, an denen bestätigt oder
// selbst zurückgerollt wird, und darf nicht mehr über removeScripts bestätigen.
func TestDoChangeUsesGuardClock(t *testing.T) {
	raw, err := os.ReadFile("settings.go")
	if err != nil {
		t.Fatal(err)
	}
	b := string(raw)
	i := strings.Index(b, "func (p *Poller) doChange(")
	j := strings.Index(b[i:], "\n}\n")
	body := b[i : i+j]
	for _, want := range []string{"newGuardClock(time.Now)", "guard.budget(3 * time.Minute)", "guard.allows(undoMargin)", "guard.allows(confirmMargin)", "confirmScripts(rctx, cl, tag)"} {
		if !strings.Contains(body, want) {
			t.Errorf("doChange ohne %s", want)
		}
	}
	if strings.Index(body, "newGuardClock") > strings.Index(body, "installScripts(") {
		t.Error("Frist muss vor dem Anlegen des Wächters gemessen werden")
	}
}
