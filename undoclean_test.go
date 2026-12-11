package main

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
)

func TestCleanupUndo(t *testing.T) {
	ctx := context.Background()
	files := func() map[string]string {
		return map[string]string{"*A": "mm-undo-014228.backup", "*B": "flash/mm-undo-120000.backup", "*C": "kunde.backup", "*D": "mm-undo-notes.txt"}
	}
	// Kein Merker: beide Rückweg-Backups weg, alles andere bleibt.
	d := scriptDevice{scripts: map[string]string{"*1": "fremd"}, files: files()}
	done, err := cleanupUndo(ctx, newScriptDevice(t, &d))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(done)
	if strings.Join(done, ",") != "flash/mm-undo-120000.backup,mm-undo-014228.backup" {
		t.Fatalf("gelöscht: %v", done)
	}
	d.mu.Lock()
	if len(d.files) != 2 || d.files["*C"] == "" || d.files["*D"] == "" {
		t.Fatalf("übrig: %v", d.files)
	}
	d.mu.Unlock()

	// Merker steht: ein Wächter wartet noch auf seine Datei – nichts löschen.
	d2 := scriptDevice{scripts: map[string]string{"*1": "mm-undo-150000"}, files: files()}
	done, err = cleanupUndo(ctx, newScriptDevice(t, &d2))
	if err != nil || len(done) != 0 {
		t.Fatalf("trotz Merker gelöscht: %v %v", done, err)
	}
	d2.mu.Lock()
	if len(d2.files) != 4 {
		t.Fatalf("übrig: %v", d2.files)
	}
	d2.mu.Unlock()
}

// doChange plant das Aufräumen für jeden Ausgang ohne Bestätigung ein und räumt vor jeder
// Änderung auf; der Backup-Job räumt auch auf.
func TestCleanupUndoHooks(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	s := read("settings.go")
	i := strings.Index(s, "func (p *Poller) doChange(")
	body := s[i : i+strings.Index(s[i:], "\n}\n")]
	for _, want := range []string{"p.cleanupUndoStep(ctx, cl, x, name)", "p.cleanupUndoLater(id, guard.fires)", "confirmed = true"} {
		if !strings.Contains(body, want) {
			t.Errorf("doChange ohne %s", want)
		}
	}
	if strings.Index(body, "cleanupUndoStep") > strings.Index(body, "installScripts(") {
		t.Error("Aufräumen muss vor dem eigenen Merker laufen")
	}
	b := read("backup.go")
	j := strings.Index(b, "func (p *Poller) backupJob(")
	if !strings.Contains(b[j:j+strings.Index(b[j:], "\n}\n")], "p.cleanupUndoStep(") {
		t.Error("backupJob räumt nicht auf")
	}
}
