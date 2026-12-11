package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestHaltsUpdates(t *testing.T) {
	if haltsUpdates(fmt.Errorf("Update-Server nicht erreichbar")) || haltsUpdates(nil) {
		t.Fatal("Fehler vor der Installation darf nicht anhalten")
	}
	e := fmt.Errorf("Job: %w", broke(fmt.Errorf("nach Neustart RouterOS 7.25.1 statt 7.25.2")))
	if !haltsUpdates(e) || !strings.Contains(e.Error(), "statt 7.25.2") {
		t.Fatalf("%v", e)
	}
	if broke(nil) != nil {
		t.Fatal("broke(nil)")
	}
}

func TestCanaryFirst(t *testing.T) {
	ids := []string{"a", "b", "c"}
	for canary, want := range map[string]string{"": "a,b,c", "c": "c,a,b", "a": "a,b,c", "x": "a,b,c"} {
		if got := strings.Join(canaryFirst(ids, canary), ","); got != want {
			t.Errorf("Testgerät %q: %s statt %s", canary, got, want)
		}
	}
	if strings.Join(ids, ",") != "a,b,c" {
		t.Fatal("Eingabe verändert")
	}
}

// Ein Fehler nach Beginn der Installation hält den Auftrag an; ein Fehler davor nicht.
func TestRunInOrderHalt(t *testing.T) {
	items := []pendingJob{{id: "c1", name: "Test"}, {id: "a", name: "A"}, {id: "b", name: "B"}}
	run := func(failing map[string]error) (ran []string, errs map[string]error) {
		errs = map[string]error{}
		fn := func(_ context.Context, id string, _ *Job) error { ran = append(ran, id); return failing[id] }
		runInOrder(items, func(it pendingJob, f func(context.Context, string, *Job) error) error {
			err := f(context.Background(), it.id, nil)
			errs[it.id] = err
			return err
		}, fn)
		return
	}
	ran, errs := run(map[string]error{"c1": broke(fmt.Errorf("nach Neustart RouterOS alt"))})
	if strings.Join(ran, ",") != "c1" {
		t.Fatalf("ausgeführt: %v", ran)
	}
	for _, id := range []string{"a", "b"} {
		if errs[id] == nil || !strings.Contains(errs[id].Error(), "angehalten") || !strings.Contains(errs[id].Error(), "Test") {
			t.Fatalf("%s: %v", id, errs[id])
		}
	}
	ran, _ = run(map[string]error{"a": fmt.Errorf("nicht erreichbar")})
	if strings.Join(ran, ",") != "c1,a,b" {
		t.Fatalf("ausgeführt %v", ran)
	}
}

func TestSameDevice(t *testing.T) {
	if !sameDevice(map[string]string{"software-id": "ABCD-1234"}, "ABCD-1234") ||
		!sameDevice(map[string]string{"system-id": "chr-xyz"}, "chr-xyz") ||
		!sameDevice(map[string]string{"software-id": "X"}, "") {
		t.Fatal("gleiches Gerät abgelehnt")
	}
	if sameDevice(map[string]string{"software-id": "WXYZ-9999"}, "ABCD-1234") {
		t.Fatal("anderes Gerät angenommen")
	}
	e := errOtherDevice{ip: "10.0.0.5", want: "ABCD-1234", got: "WXYZ-9999"}.Error()
	if !strings.Contains(e, "WXYZ-9999 statt ABCD-1234") || !strings.Contains(e, "nichts ausgeführt") {
		t.Fatal(e)
	}
}

// session prüft die Identität; updateDevice markiert alle Fehler ab der Installation.
func TestIdentityAndWaveHooks(t *testing.T) {
	b, err := os.ReadFile("updater.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "func (p *Poller) session(")
	if !strings.Contains(s[i:i+strings.Index(s[i:], "\n}\n")], "checkIdentity(ctx, cl, d.IP, d.SoftwareID)") {
		t.Error("session ohne Identitätsprüfung")
	}
	i = strings.Index(s, "func (p *Poller) updateDevice(")
	body := s[i : i+strings.Index(s[i:], "\n}\n")]
	inst := strings.Index(body, "/system/package/update/install")
	for _, line := range strings.Split(body[inst:], "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "return ") && l != "return nil" && !strings.HasPrefix(l, "return broke(") {
			t.Errorf("nach der Installation ohne broke(): %s", l)
		}
	}
}

func TestSaveAutoUpdateCanary(t *testing.T) {
	dir := t.TempDir()
	st := newStore(dir)
	p := newPoller(Config{DataDir: dir}, st, nil)
	a, _ := st.Observe(Device{SoftwareID: "AAAA-0001", IP: "10.0.0.1", Identity: "ap1"}, "api")
	b, _ := st.Observe(Device{SoftwareID: "BBBB-0002", IP: "10.0.0.2", Identity: "ap2"}, "api")
	base := AutoUpdate{Time: "03:00", Days: []int{0}}
	in := base
	in.Devices, in.Canary = []string{a}, b
	if err := p.SaveAutoUpdate(in); err == nil || !strings.Contains(err.Error(), "ausgewählten") {
		t.Fatalf("Testgerät außerhalb der Auswahl angenommen: %v", err)
	}
	in.Canary = "XXXX-9999"
	if err := p.SaveAutoUpdate(in); err == nil {
		t.Fatal("unbekanntes Testgerät angenommen")
	}
	in.Devices, in.Canary = nil, b // alle Geräte → jedes darf Testgerät sein
	if err := p.SaveAutoUpdate(in); err != nil {
		t.Fatal(err)
	}
	if got := p.AutoUpdateCfg().Canary; got != b {
		t.Fatalf("gespeichert %q", got)
	}
}
