package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The owner's case: ShaderSync started an hour into the game, which then exited.
func TestSessionAlreadyRunningAtStart(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 17, 0, 0, 0, time.Local)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	gameStart := t0.Add(-time.Hour)
	s := Session{Quiet: time.Minute, MinPlay: 2 * time.Minute}
	if s.Tick(true, "vodka.exe", gameStart, at(0)) != SessionStarted || !s.WasRunning() {
		t.Fatal("first sample with the game running")
	}
	s.Tick(true, "vodka.exe", gameStart, at(67))
	s.Tick(false, "", time.Time{}, at(70))
	if ev := s.Tick(false, "", time.Time{}, at(130)); ev != SessionEnded {
		t.Fatal("a session running before ShaderSync started must be backed up, got", ev)
	}
	if p := s.Played().Round(time.Minute); p != 61*time.Minute {
		t.Fatal("length must run from the process creation time:", p)
	}

	// even when the creation time cannot be read, it is backed up
	s2 := Session{Quiet: time.Minute, MinPlay: 2 * time.Minute}
	s2.Tick(true, "vodka.exe", time.Time{}, at(0))
	s2.Tick(true, "vodka.exe", time.Time{}, at(30))
	s2.Tick(false, "", time.Time{}, at(33))
	if ev := s2.Tick(false, "", time.Time{}, at(100)); ev != SessionEnded {
		t.Fatal("got", ev)
	}
}

func TestSessionLengthFromCreationTime(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 17, 0, 0, 0, time.Local)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	s := Session{Quiet: time.Minute, MinPlay: 2 * time.Minute}
	s.Tick(false, "", time.Time{}, at(0)) // ShaderSync is watching before the game
	// a probe seen from its start: still short
	s.Tick(true, "vodka.exe", at(2), at(3))
	s.Tick(true, "vodka.exe", at(2), at(40))
	s.Tick(false, "", time.Time{}, at(43))
	if ev := s.Tick(false, "", time.Time{}, at(103)); ev != SessionShort || s.WasRunning() {
		t.Fatal("got", ev)
	}
	// the game started 100 s before ShaderSync's sample saw it, ran 130 s in total
	s.Tick(true, "vodka.exe", at(200), at(300))
	s.Tick(true, "vodka.exe", at(200), at(330))
	s.Tick(false, "", time.Time{}, at(333))
	if ev := s.Tick(false, "", time.Time{}, at(400)); ev != SessionEnded || s.Played() != 130*time.Second {
		t.Fatal("got", ev, s.Played())
	}
	// a child that started earlier than the first process seen moves the start back
	s.Tick(true, "vodka.exe", at(1000), at(1003))
	s.Tick(true, "vodka.exe", at(990), at(1006))
	if s.Started() != at(990) {
		t.Fatal("start:", s.Started())
	}
}

func TestTrackerCreationTime(t *testing.T) {
	SetGameExes([]string{"vodka.exe"})
	defer SetGameExes(nil)
	base := time.Date(2026, 12, 24, 16, 0, 0, 0, time.Local)
	created := map[uint32]time.Time{10: base.Add(time.Minute), 11: base}
	calls := 0
	tr := GameTracker{Created: func(pid uint32) time.Time { calls++; return created[pid] }}
	noPath := func(uint32) string { return "" }
	ps := []proc{{pid: 10, ppid: 1, name: "vodka.exe"}, {pid: 11, ppid: 10, name: "child.exe"}}
	tr.Scan(ps, nil, noPath)
	if !tr.Started().Equal(base) {
		t.Fatal("earliest:", tr.Started())
	}
	tr.Scan(ps, nil, noPath)
	if calls != 2 {
		t.Fatal("creation times must be read once per process:", calls)
	}
	// pid 11 reused by another program: read again, and it is no longer in the game
	created[11] = base.Add(2 * time.Hour)
	tr.Scan([]proc{{pid: 10, ppid: 1, name: "vodka.exe"}, {pid: 11, ppid: 1, name: "other.exe"}}, nil, noPath)
	if !tr.Started().Equal(base.Add(time.Minute)) {
		t.Fatal("after reuse:", tr.Started())
	}
	if c := processCreated(uint32(os.Getpid())); c.IsZero() || c.After(time.Now()) {
		t.Fatal("own creation time:", c)
	}
}

func TestUnrestoredUploads(t *testing.T) {
	store := &memStore{objs: map[string][]byte{}}
	a := fakeEnv(t.TempDir())
	write(t, filepath.Join(a.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	if _, err := newEngine(t, store, a, "K/1").Backup(true); err != nil {
		t.Fatal(err)
	}
	// started while the game ran (no restore): a cache missing cloud files is not uploaded
	b := fakeEnv(t.TempDir())
	write(t, filepath.Join(b.LocalAppData, `NVIDIA\DXCache\b.nvph`), "b")
	if _, err := newEngine(t, store, b, "K/1").Backup(false); err == nil || !strings.Contains(err.Error(), "did not restore") {
		t.Fatal("a partial cache replaced the cloud copy:", err)
	}
	// one holding every cloud file and more is
	c := fakeEnv(t.TempDir())
	write(t, filepath.Join(c.LocalAppData, `NVIDIA\DXCache\a.nvph`), "a")
	write(t, filepath.Join(c.LocalAppData, `NVIDIA\DXCache\c.nvph`), "c")
	if msg, err := newEngine(t, store, c, "K/1").Backup(false); err != nil || !strings.HasPrefix(msg, "Backed up") {
		t.Fatal(msg, err)
	}

	// saves: unchecked but strictly newer than the cloud copy go up
	t0 := time.Date(2026, 12, 24, 18, 16, 0, 0, time.Local)
	ea, sa := savesEngine(t, store, t.TempDir())
	writeAt(t, filepath.Join(sa, `p\SARC0000\data`), "cloud", t0)
	ea.Restore()
	ea.Backup(false)
	eb, sb := savesEngine(t, store, t.TempDir())
	writeAt(t, filepath.Join(sb, `p\SARC0000\data`), "played an hour", t0.Add(time.Hour))
	if msg := eb.BackupSaves(false); !strings.Contains(msg, "Saves uploaded") {
		t.Fatal(msg)
	}
}
