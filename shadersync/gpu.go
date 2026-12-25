package main

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// GPU is the display adapter whose driver writes the shader cache.
type GPU struct {
	Name   string // "NVIDIA GeForce RTX 5060"
	Driver string // "581.57" for NVIDIA, the Windows driver version otherwise
	Vendor string
	WinVer string // Windows driver version, e.g. 32.0.15.8157
}

// Display adapter device class.
const displayClass = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

// Adapters that never compile game shaders (rental remote-desktop drivers and the like).
var virtualGPU = regexp.MustCompile(`(?i)basic|virtual|remote|parsec|meta|indirect|hyper-v|vmware|citrix|spacedesk|sunshine|idd`)

// NvidiaVersion turns the Windows driver version into the NVIDIA one:
// the last five digits of the last two fields, 32.0.15.8157 -> 581.57.
func NvidiaVersion(win string) string {
	p := strings.Split(win, ".")
	if len(p) != 4 {
		return win
	}
	d := p[2] + p[3]
	if len(d) < 5 {
		return win
	}
	d = d[len(d)-5:]
	return d[:3] + "." + d[3:]
}

type adapter struct{ desc, ver, provider string }

// PickGPU chooses the adapter to key the cache on: an NVIDIA one first, else
// the first real adapter.
func PickGPU(list []adapter) (GPU, error) {
	var best *adapter
	for i := range list {
		a := &list[i]
		if a.desc == "" || a.ver == "" || virtualGPU.MatchString(a.desc) {
			continue
		}
		if isNvidia(*a) {
			best = a
			break
		}
		if best == nil {
			best = a
		}
	}
	if best == nil {
		return GPU{}, errors.New("no GPU driver found in the registry")
	}
	g := GPU{Name: best.desc, Vendor: best.provider, WinVer: best.ver, Driver: best.ver}
	if isNvidia(*best) {
		g.Driver = NvidiaVersion(best.ver)
	}
	return g, nil
}

func isNvidia(a adapter) bool {
	return strings.Contains(strings.ToUpper(a.provider+" "+a.desc), "NVIDIA")
}

// DetectGPU reads the adapters from the registry (no shell, no WMI).
func DetectGPU() (GPU, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClass, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return GPU{}, err
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return GPU{}, err
	}
	var list []adapter
	for _, n := range names {
		if len(n) != 4 { // 0000, 0001, ...; skips "Configuration" and "Properties"
			continue
		}
		sk, err := registry.OpenKey(k, n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		var a adapter
		a.desc, _, _ = sk.GetStringValue("DriverDesc")
		a.ver, _, _ = sk.GetStringValue("DriverVersion")
		a.provider, _, _ = sk.GetStringValue("ProviderName")
		sk.Close()
		list = append(list, a)
	}
	return PickGPU(list)
}
