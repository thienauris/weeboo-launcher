package main

import (
	"regexp"
	"sort"
	"strings"
	"time"
)

// Prefix is where every ShaderSync object lives in the bucket.
const Prefix = "shadersync/"

var (
	trademarks = regexp.MustCompile(`(?i)\((r|tm|c)\)`)
	unsafeRun  = regexp.MustCompile(`[^A-Za-z0-9._]+`)
)

// Sanitize turns a GPU name or driver version into one safe path segment:
// "NVIDIA GeForce RTX 5060 (TM)" -> "NVIDIA-GeForce-RTX-5060".
func Sanitize(s string) string {
	s = trademarks.ReplaceAllString(s, "")
	s = unsafeRun.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-.")
	if s == "" {
		return "unknown"
	}
	return s
}

// CacheKey is "<gpu-name>/<driver-version>": a driver shader cache is only
// valid for the exact GPU and driver that wrote it.
func CacheKey(g GPU) string { return Sanitize(g.Name) + "/" + Sanitize(g.Driver) }

// CacheKeyVodka adds the Vodka version, "<gpu>/<driver>/vodka-<version>", so a
// Vodka upgrade never restores a cache an older Vodka wrote. No version: CacheKey.
func CacheKeyVodka(g GPU, vodka string) string {
	if vodka == "" {
		return CacheKey(g)
	}
	return CacheKey(g) + "/vodka-" + Sanitize(vodka)
}

// ObjectKey names one backup: shadersync/<gpu>/<driver>[/vodka-<v>]/<UTC stamp>-<fingerprint>.zip
func ObjectKey(cacheKey string, t time.Time, fp string) string {
	return Prefix + cacheKey + "/" + t.UTC().Format("20060102T150405Z") + "-" + fp + ".zip"
}

// Version is one backup in the bucket.
type Version struct {
	Key   string
	Stamp string // 20060102T150405Z, sorts by time
	FP    string
	Size  int64
}

// ParseObjectKey reads an ObjectKey back. ok is false for anything else in the
// prefix (for example the published exe).
func ParseObjectKey(key string) (cacheKey, stamp, fp string, ok bool) {
	if !strings.HasPrefix(key, Prefix) || !strings.HasSuffix(key, ".zip") {
		return "", "", "", false
	}
	rest := strings.TrimSuffix(strings.TrimPrefix(key, Prefix), ".zip")
	i := strings.LastIndex(rest, "/")
	if i < 0 {
		return "", "", "", false
	}
	cacheKey, name := rest[:i], rest[i+1:]
	if n := strings.Count(cacheKey, "/"); n != 1 && n != 2 {
		return "", "", "", false
	}
	stamp, fp, found := strings.Cut(name, "-")
	if !found || len(stamp) != 16 || fp == "" {
		return "", "", "", false
	}
	if _, err := time.Parse("20060102T150405Z", stamp); err != nil {
		return "", "", "", false
	}
	return cacheKey, stamp, fp, true
}

// SortVersions puts the newest backup first.
func SortVersions(v []Version) {
	sort.Slice(v, func(i, j int) bool { return v[i].Stamp > v[j].Stamp })
}
