package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// PartNames are the three things ShaderSync keeps, each deciding on its own
// whether to upload.
var PartNames = []string{"Shader cache", "Settings", "Saves"}

// PartStatus is the last restore and the last upload of one part, each with its time.
type PartStatus struct {
	Restore string `json:"restore,omitempty"`
	Upload  string `json:"upload,omitempty"`
}

// Line is the part's line in the window.
func (p PartStatus) Line(name string) string {
	r, u := p.Restore, p.Upload
	if r == "" {
		r = "-"
	}
	if u == "" {
		u = "-"
	}
	return name + ":  last restore " + r + "   |   last upload " + u
}

func (e *Engine) partsPath() string { return filepath.Join(e.StateDir, "parts.json") }

// Parts returns the status of every part (loaded from the last run in this rental).
func (e *Engine) Parts() map[string]PartStatus {
	e.partsMu.Lock()
	defer e.partsMu.Unlock()
	e.loadParts()
	out := map[string]PartStatus{}
	for k, v := range e.parts {
		out[k] = v
	}
	return out
}

func (e *Engine) loadParts() {
	if e.parts != nil {
		return
	}
	e.parts = map[string]PartStatus{}
	if b, err := os.ReadFile(e.partsPath()); err == nil {
		json.Unmarshal(b, &e.parts)
	}
}

func (e *Engine) setPart(name string, fn func(p *PartStatus)) {
	e.partsMu.Lock()
	e.loadParts()
	p := e.parts[name]
	fn(&p)
	e.parts[name] = p
	b, _ := json.MarshalIndent(e.parts, "", "  ")
	out := map[string]PartStatus{}
	for k, v := range e.parts {
		out[k] = v
	}
	e.partsMu.Unlock()
	os.MkdirAll(e.StateDir, 0o755)
	writeAtomic(e.partsPath(), b)
	if e.OnParts != nil {
		e.OnParts(out)
	}
}

func stamped(text string) string { return time.Now().Format("15:04") + " " + text }

func (e *Engine) partRestore(name, text string) {
	e.setPart(name, func(p *PartStatus) { p.Restore = stamped(text) })
}

func (e *Engine) partUpload(name, text string) {
	e.setPart(name, func(p *PartStatus) { p.Upload = stamped(text) })
}
