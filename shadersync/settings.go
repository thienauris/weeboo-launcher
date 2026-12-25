package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Vodka names each translated pipeline by a hash of what it translated, and
// the launcher's options decide that translation: the launch options in
// launcher-config.json and the graphics settings in data\7952987A\settings.ini
// (launcher/src-tauri/src/config.rs and settings.rs; process/environment.rs
// passes both to vodka.exe as LARP_* variables). A fresh rental starts with
// the launcher's defaults, and PC Setup's "Apply recommended" (pcsetup.rs
// recommended_preset) changes the console profile, so the restored pipelines
// no longer match and the game compiles them again. ShaderSync therefore
// keeps these two files, and only these: saves sit next to settings.ini in
// data\7952987A and are never read or written.

// VodkaTitleDir is the folder in Vodka's data folder that holds settings.ini.
const VodkaTitleDir = "7952987A"

// SettingsTarget says where the Vodka launcher keeps its settings on this PC.
type SettingsTarget struct {
	Config   string // launcher-config.json, which may not exist yet
	DataDir  string // Vodka's data folder when the config names none that exists here
	CacheDir string // the folder ShaderSync restores the Vodka cache into
}

// VodkaSettings is the cloud copy of the two settings files.
type VodkaSettings struct {
	Saved          string `json:"saved"`
	LauncherConfig string `json:"launcherConfig,omitempty"`
	SettingsINI    string `json:"settingsIni,omitempty"`
}

// sum identifies the owner's settings: the launcher config without this PC's
// folders and display, in a canonical form, and settings.ini. A copy restored
// onto another PC therefore has the same sum as the cloud copy.
func (s VodkaSettings) sum() string {
	h := sha256.Sum256([]byte(portableConfig(s.LauncherConfig) + "\x00" + s.SettingsINI))
	return hex.EncodeToString(h[:])
}

// portableConfig is a launcher config without "paths" and the machine launch
// options, with sorted keys and numbers kept as written.
func portableConfig(text string) string {
	if text == "" {
		return ""
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var c map[string]any
	if d.Decode(&c) != nil || c == nil {
		return text
	}
	delete(c, "paths")
	if l, ok := c["launch"].(map[string]any); ok {
		for _, k := range machineLaunchKeys {
			delete(l, k)
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return text
	}
	return string(b)
}

// settingsState survives restarts of the app within one rental session.
type settingsState struct {
	Restored bool   `json:"restored"` // the cloud copy was restored, or there was none
	Uploaded string `json:"uploaded"` // sum of the copy last uploaded or restored
}

func (e *Engine) settingsStatePath() string {
	return filepath.Join(e.StateDir, "vodka-settings-state.json")
}

func (e *Engine) loadSettingsState() settingsState {
	var s settingsState
	if b, err := os.ReadFile(e.settingsStatePath()); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func (e *Engine) saveSettingsState(s settingsState) {
	b, _ := json.MarshalIndent(s, "", "  ")
	os.MkdirAll(e.StateDir, 0o755)
	writeAtomic(e.settingsStatePath(), b)
}

// launcherPathKeys are the folders in launcher-config.json's "paths".
var launcherPathKeys = []string{"gameDir", "larpExe", "dataDir", "cacheDir", "bindings", "shaderReplace", "modsDir"}

// machineLaunchKeys are launch options that belong to this PC, not the owner.
var machineLaunchKeys = []string{"gameDisplay"}

// vodkaDataDir is the data folder named in a launcher-config.json text, else fallback.
func vodkaDataDir(config []byte, fallback string) string {
	var c struct {
		Paths struct {
			DataDir string `json:"dataDir"`
		} `json:"paths"`
	}
	if json.Unmarshal(trimBOM(config), &c) == nil && strings.TrimSpace(c.Paths.DataDir) != "" {
		return filepath.Clean(strings.TrimSpace(c.Paths.DataDir))
	}
	return fallback
}

// settingsINI is settings.ini for a launcher-config.json text and the fallback data folder.
func settingsINI(config []byte, dataDir string) string {
	d := vodkaDataDir(config, dataDir)
	if d == "" {
		return ""
	}
	return filepath.Join(d, VodkaTitleDir, "settings.ini")
}

func trimBOM(b []byte) []byte { return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) }

// ReadVodkaSettings reads this PC's settings files; both empty means none.
func ReadVodkaSettings(t SettingsTarget) VodkaSettings {
	var s VodkaSettings
	cfg, _ := os.ReadFile(t.Config)
	if len(cfg) > 0 && json.Valid(trimBOM(cfg)) {
		s.LauncherConfig = string(trimBOM(cfg))
	}
	if p := settingsINI(cfg, t.DataDir); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			s.SettingsINI = string(b)
		}
	}
	return s
}

// MergeLauncherConfig is the owner's launcher-config.json with this PC's
// folders. With a local config its "paths" and machine launch options are
// kept. Without one, a folder from the last PC is kept only if it exists
// here; the data and cache folders fall back to the ones ShaderSync uses.
func MergeLauncherConfig(cloud, local []byte, t SettingsTarget) ([]byte, error) {
	var c map[string]json.RawMessage
	if err := json.Unmarshal(trimBOM(cloud), &c); err != nil {
		return nil, fmt.Errorf("cloud launcher-config.json: %w", err)
	}
	var l map[string]json.RawMessage
	if len(local) > 0 && json.Unmarshal(trimBOM(local), &l) == nil {
		if p, ok := l["paths"]; ok {
			c["paths"] = p
		} else {
			delete(c, "paths")
		}
		var cl, ll map[string]json.RawMessage
		if json.Unmarshal(c["launch"], &cl) == nil && cl != nil {
			json.Unmarshal(l["launch"], &ll)
			for _, k := range machineLaunchKeys {
				if v, ok := ll[k]; ok {
					cl[k] = v
				} else {
					delete(cl, k)
				}
			}
			c["launch"], _ = json.Marshal(cl)
		}
	} else {
		var paths map[string]json.RawMessage
		json.Unmarshal(c["paths"], &paths)
		if paths == nil {
			paths = map[string]json.RawMessage{}
		}
		for _, k := range launcherPathKeys {
			var v string
			json.Unmarshal(paths[k], &v)
			v = strings.TrimSpace(v)
			if v != "" {
				if _, err := os.Stat(v); err != nil {
					v = ""
				}
			}
			switch {
			case k == "cacheDir" && t.CacheDir != "":
				v = t.CacheDir
			case k == "dataDir" && v == "":
				v = t.DataDir
			}
			paths[k], _ = json.Marshal(v)
		}
		c["paths"], _ = json.Marshal(paths)
		var cl map[string]json.RawMessage
		if json.Unmarshal(c["launch"], &cl) == nil && cl != nil {
			for _, k := range machineLaunchKeys {
				delete(cl, k)
			}
			c["launch"], _ = json.Marshal(cl)
		}
	}
	out, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + tmpSuffix
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return replaceFile(tmp, path)
}

// putSettingsFile writes one settings file if it differs, keeping the old one
// as <name>.before-shadersync. It reports whether the file changed.
func putSettingsFile(path string, b []byte) (bool, error) {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, b) {
		return false, nil
	}
	if err == nil {
		os.WriteFile(path+".before-shadersync", old, 0o644)
	}
	return true, writeAtomic(path, b)
}

// RestoreSettings puts the owner's Vodka settings files in place before the
// launcher starts. It returns a sentence for the restore message, "" if none.
func (e *Engine) RestoreSettings() string {
	if e.VodkaSettings == nil {
		return ""
	}
	t, ok := e.VodkaSettings()
	if !ok || e.SettingsKey == "" {
		return ""
	}
	st := e.loadSettingsState()
	if e.LauncherRunning != nil {
		if exe, running := e.LauncherRunning(); running {
			e.Logf("Vodka settings not restored: %s is open and would overwrite them", exe)
			return "The Vodka launcher is open, so its settings were not restored. Close it and press Restore."
		}
	}
	tmp, cleanup, err := e.tempFile("vodka-settings.json")
	if err != nil {
		e.Logf("Vodka settings: %v", err)
		return ""
	}
	defer cleanup()
	if err := e.Store.Get(e.SettingsKey, tmp, 0, nil); errors.Is(err, ErrNotFound) {
		e.Logf("no Vodka settings in the cloud yet; this PC's are uploaded with the next backup")
		e.partRestore("Settings", "none in the cloud yet")
		st.Restored = true
		e.saveSettingsState(st)
		return ""
	} else if err != nil {
		e.Logf("Vodka settings not restored: %v", err)
		return "Vodka settings could not be read from the cloud (see log)."
	}
	var s VodkaSettings
	b, _ := os.ReadFile(tmp)
	if err := json.Unmarshal(b, &s); err != nil {
		e.Logf("Vodka settings not restored: the cloud copy is damaged: %v", err)
		return "The cloud copy of the Vodka settings is damaged, so it was not restored."
	}
	local, _ := os.ReadFile(t.Config)
	cfg := local
	var changed []string
	if s.LauncherConfig != "" {
		merged, err := MergeLauncherConfig([]byte(s.LauncherConfig), local, t)
		if err != nil {
			e.Logf("Vodka settings not restored: %v", err)
			return "The cloud copy of the Vodka settings is damaged, so it was not restored."
		}
		if c, err := putSettingsFile(t.Config, merged); err != nil {
			e.Logf("could not write %s: %v", t.Config, err)
			return "Vodka settings could not be written (see log)."
		} else if c {
			changed = append(changed, "launcher-config.json")
		}
		cfg = merged
	}
	if s.SettingsINI == "" {
		e.Logf("the cloud copy has no settings.ini: the PC that uploaded it had none (Vodka writes it only after a setting is changed)")
	} else {
		p := settingsINI(cfg, t.DataDir)
		if p == "" {
			e.Logf("settings.ini not restored: Vodka's data folder is unknown")
		} else if c, err := putSettingsFile(p, []byte(s.SettingsINI)); err != nil {
			e.Logf("could not write %s: %v", p, err)
			return "Vodka settings could not be written (see log)."
		} else if c {
			changed = append(changed, p)
		}
	}
	st.Restored, st.Uploaded = true, s.sum()
	e.saveSettingsState(st)
	e.settingsChanged = len(changed) > 0
	if len(changed) == 0 {
		e.Logf("Vodka settings from %s already in place", s.Saved)
		e.partRestore("Settings", "already in place")
		return ""
	}
	e.partRestore("Settings", "restored "+nFiles(len(changed)))
	e.Logf("Vodka settings restored from %s (this PC's folders kept): %s", s.Saved, strings.Join(changed, ", "))
	return "Vodka settings restored."
}

// BackupSettings uploads the Vodka settings files when they differ from the
// cloud copy. Without force it never replaces a cloud copy this session did
// not restore. It returns a sentence for the backup message, "" if none.
func (e *Engine) BackupSettings(force bool) string {
	if e.VodkaSettings == nil {
		return ""
	}
	t, ok := e.VodkaSettings()
	if !ok || e.SettingsKey == "" {
		return ""
	}
	s := ReadVodkaSettings(t)
	if s.LauncherConfig == "" && s.SettingsINI == "" {
		return ""
	}
	st := e.loadSettingsState()
	cloud, err := e.cloudSettings()
	if err != nil {
		e.Logf("Vodka settings not uploaded: %v", err)
		return ""
	}
	if cloud != nil && cloud.sum() == s.sum() {
		e.Logf("Settings unchanged, nothing to upload")
		e.partUpload("Settings", "unchanged")
		return ""
	}
	if !force && !st.Restored && cloud != nil {
		e.Logf("Vodka settings not uploaded: this session did not restore the cloud copy first (Back up now uploads them)")
		return ""
	}
	var what []string
	if cloud == nil || portableConfig(cloud.LauncherConfig) != portableConfig(s.LauncherConfig) {
		what = append(what, "launcher-config.json")
	}
	if cloud == nil || cloud.SettingsINI != s.SettingsINI {
		what = append(what, "settings.ini")
	}
	s.Saved = time.Now().Format("2006-01-02 15:04")
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp, cleanup, err := e.tempFile("vodka-settings.json")
	if err != nil {
		e.Logf("Vodka settings: %v", err)
		return ""
	}
	defer cleanup()
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		e.Logf("Vodka settings: %v", err)
		return ""
	}
	if err := e.Store.Put(e.SettingsKey, tmp, nil); err != nil {
		e.Logf("Vodka settings not uploaded: %v", err)
		return "Vodka settings could not be uploaded (see log)."
	}
	if err := e.putSettingsManifest(s); err != nil {
		e.Logf("could not upload the settings manifest: %v", err)
	}
	st.Restored, st.Uploaded = true, s.sum()
	e.saveSettingsState(st)
	e.Logf("Vodka settings uploaded, changed: %s", strings.Join(what, ", "))
	e.partUpload("Settings", "uploaded "+nFiles(len(what)))
	return "Vodka settings uploaded."
}

// cloudSettings downloads the cloud copy; nil, nil when there is none.
func (e *Engine) cloudSettings() (*VodkaSettings, error) {
	tmp, cleanup, err := e.tempFile("vodka-settings.json")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := e.Store.Get(e.SettingsKey, tmp, 0, nil); errors.Is(err, ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		return nil, err
	}
	var s VodkaSettings
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("the cloud copy is damaged: %w", err)
	}
	return &s, nil
}

// putSettingsManifest uploads <settings>.manifest.json: each file's size and SHA-256.
func (e *Engine) putSettingsManifest(s VodkaSettings) error {
	m := CloudManifest{Archive: filepath.Base(e.SettingsKey)}
	for _, f := range []struct{ name, text string }{{"launcher-config.json", s.LauncherConfig}, {"settings.ini", s.SettingsINI}} {
		if f.text != "" {
			h := sha256.Sum256([]byte(f.text))
			m.Files = append(m.Files, CloudFile{Path: f.name, Size: int64(len(f.text)), SHA256: hex.EncodeToString(h[:])})
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, cleanup, err := e.tempFile("manifest.json")
	if err != nil {
		return err
	}
	defer cleanup()
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return e.Store.Put(strings.TrimSuffix(e.SettingsKey, ".json")+".manifest.json", tmp, nil)
}

// SettingsChanged reports whether the last restore wrote a settings file.
func (e *Engine) SettingsChanged() bool { return e.settingsChanged }
