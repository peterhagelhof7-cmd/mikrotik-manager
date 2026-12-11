package main

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/go-routeros/routeros/v3"
)

// Rückweg-Backups mm-undo-<tag>.backup liegen unverschlüsselt auf dem Gerät. Beim Bestätigen
// löscht der Manager sie sofort. Rollt der Wächter zurück, lädt er genau diese Datei – löschen
// kann sie dann niemand, sie bliebe liegen. Darum räumt der Manager sie später auf:
//   - nach einer nicht bestätigten Änderung im Hintergrund, sobald das Gerät wieder antwortet,
//   - vor jeder Änderung (nach dem Backup) und bei jedem Backup-Job (nachts, „Jetzt sichern“).
// Steht noch ein Merker mm-undo-*, wartet ein Wächter auf seine Datei: dann wird nichts gelöscht.

// undoLeftovers wählt aus der Dateiliste die Rückweg-Backups, die gelöscht werden dürfen:
// keine, solange irgendein Merker steht.
func undoLeftovers(files, scripts []map[string]string) []map[string]string {
	for _, s := range scripts {
		if strings.HasPrefix(s["name"], "mm-undo") {
			return nil
		}
	}
	var out []map[string]string
	for _, f := range files {
		b := path.Base(f["name"])
		if strings.HasPrefix(b, "mm-undo-") && strings.HasSuffix(b, ".backup") && f["type"] != "directory" {
			out = append(out, f)
		}
	}
	return out
}

// cleanupUndo löscht liegengebliebene Rückweg-Backups und liefert ihre Namen.
func cleanupUndo(ctx context.Context, cl *routeros.Client) ([]string, error) {
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	scripts, err := printAll(rctx, cl, "/system/script/print", "=.proplist=name")
	if err != nil {
		return nil, err
	}
	files, err := printAll(rctx, cl, "/file/print", "=.proplist=.id,name,type")
	if err != nil {
		return nil, err
	}
	var done []string
	for _, f := range undoLeftovers(files, scripts) {
		if _, err := cl.RunContext(rctx, "/file/remove", "=numbers="+f[".id"]); err != nil {
			return done, err
		}
		done = append(done, f["name"])
	}
	return done, nil
}

// cleanupUndoLater räumt nach einer nicht bestätigten Änderung auf: wartet, bis der Wächter
// gefeuert und das Gerät (nach dem Laden des Backups) neu gestartet hat, und versucht es dann
// bis zu 30 min lang jede Minute. Läuft gerade eine Aktion am Gerät, wird gewartet.
func (p *Poller) cleanupUndoLater(id string, fires time.Time) {
	go func() {
		start := time.Until(fires) + 90*time.Second
		if start < 0 {
			start = 0
		}
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(start):
		}
		for i := 0; i < 30; i++ {
			if p.tryCleanupUndo(id) {
				return
			}
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
}

// tryCleanupUndo: true, wenn erledigt (gelöscht oder nichts zu tun).
func (p *Poller) tryCleanupUndo(id string) bool {
	if j, ok := p.jobs.Get(id); ok && j.Running {
		return false
	}
	ctx, cancel := context.WithTimeout(p.ctx, time.Minute)
	defer cancel()
	cl, err := p.session(ctx, id)
	if err != nil {
		return false
	}
	defer cl.Close()
	done, err := cleanupUndo(ctx, cl)
	if err != nil {
		return false
	}
	if len(done) > 0 {
		p.noteUndoCleanup(id, done)
	}
	return true
}

// noteUndoCleanup vermerkt das Aufräumen außerhalb eines Jobs im Geräteverlauf.
func (p *Poller) noteUndoCleanup(id string, done []string) {
	p.hist.Add(id, "Manager", "Rückweg-Backup gelöscht", strings.Join(done, ", ")+" (nach Rückrollen durch den Wächter)", nil)
}

// cleanupUndoStep räumt innerhalb eines Jobs auf und schreibt das ins Job-Log.
// Fehler halten den Job nicht auf: Die Dateien werden beim nächsten Mal gelöscht.
func (p *Poller) cleanupUndoStep(ctx context.Context, cl *routeros.Client, x *Job, name string) {
	done, err := cleanupUndo(ctx, cl)
	if err == nil && len(done) > 0 {
		p.jobs.step(x, name, "alte Rückweg-Backups auf dem Gerät gelöscht: %s", strings.Join(done, ", "))
	}
}
