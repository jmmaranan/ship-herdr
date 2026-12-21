package state

import (
	"crypto/sha256"
	"fmt"
	"net"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

// MaskIPv4 scans raw (e.g. "user@100.64.12.46:22", "192.168.1.46", "ssh -p 2222 box@10.0.0.46")
// for an IPv4 address and returns a deterministic privacy-safe representation "<4hex>.<lastOctet>"
// (e.g. "a7f2.46"). Returns ("", false) when no IPv4 address is present.
func MaskIPv4(raw string) (string, bool) {
	ip, _, _ := findIPv4Span(raw)
	if ip == "" {
		return "", false
	}
	return maskParsedIPv4(ip), true
}

// MaskTargetIP replaces all embedded IPv4 addresses in target with "<4hex>.<lastOctet>" so
// private or Tailscale IPs are never exposed verbatim in screenshots, sidebars, or error strings.
func MaskTargetIP(target string) string {
	var b strings.Builder
	rest := target
	for {
		ip, start, end := findIPv4Span(rest)
		if ip == "" {
			if b.Len() == 0 {
				return target
			}
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:start])
		b.WriteString(maskParsedIPv4(ip))
		rest = rest[end:]
	}
}

func maskParsedIPv4(ipStr string) string {
	parsed := net.ParseIP(ipStr)
	v4 := parsed.To4()
	if v4 == nil {
		return ipStr
	}
	canonical := v4.String()
	sum := sha256.Sum256([]byte(canonical))
	return fmt.Sprintf("%02x%02x.%d", sum[0], sum[1], v4[3])
}

func findIPv4Span(raw string) (ip string, start, end int) {
	i := 0
	n := len(raw)
	for i < n {
		if raw[i] < '0' || raw[i] > '9' {
			i++
			continue
		}
		j := i
		for j < n && ((raw[j] >= '0' && raw[j] <= '9') || raw[j] == '.') {
			j++
		}
		cand := strings.Trim(raw[i:j], ".")
		if strings.Count(cand, ".") == 3 {
			if parsed := net.ParseIP(cand); parsed != nil && parsed.To4() != nil {
				// Recompute exact span inside raw without leading/trailing dots.
				off := strings.Index(raw[i:j], cand)
				return parsed.To4().String(), i + off, i + off + len(cand)
			}
		}
		i = j
	}
	return "", 0, 0
}

// FormatMachineLabel returns a full and compact display label for a machine.
// Local machines (name == "") return ("local", "local").
// Remote machines whose Target or Name contains an IPv4 mask the IP to "<4hex>.<lastOctet>":
//   - alias + IPv4 target -> full: "macos · a7f2.46", compact: "a7f2.46"
//   - raw IPv4 name       -> full: "a7f2.46", compact: "a7f2.46"
//   - non-IP alias/host   -> full: name, compact: name
func FormatMachineLabel(name, target string) (fullLabel, compactLabel string) {
	name = strings.TrimSpace(name)
	target = strings.TrimSpace(target)
	if name == "" {
		return "local", "local"
	}
	if maskedName, ok := MaskIPv4(name); ok {
		return maskedName, maskedName
	}
	if maskedTarget, ok := MaskIPv4(target); ok {
		return name + " · " + maskedTarget, maskedTarget
	}
	return name, name
}

const (
	// SpacePinnedGroupKey is the collapse key for the SPACES `PINNED (N)` section header.
	SpacePinnedGroupKey = "space-section:pinned"
	// SpaceUnpinnedGroupKey is the collapse key for the local-only lower `SPACES (M)` section header
	// shown when >= 1 workspace is pinned (enabling Focus Mode when collapsed).
	SpaceUnpinnedGroupKey = "space-section:spaces"
)

// SpaceMachineGroupKey returns the collapse key used in SidebarCollapsedGroups for a SPACES machine section.
func SpaceMachineGroupKey(machine string) string {
	if machine == "" {
		return "space-machine:local"
	}
	return "space-machine:" + machine
}

// SpaceWorktreeGroupKey returns the collapse key used in SidebarCollapsedGroups for an orphan
// linked-worktree repo cluster header.
func SpaceWorktreeGroupKey(machine, commonDir string) string {
	if machine == "" {
		return "space-wt:local:" + commonDir
	}
	return "space-wt:" + machine + ":" + commonDir
}

// HasRemoteMachines reports whether any remote machine is configured or referenced by a workspace/terminal.
func (s *AppState) HasRemoteMachines() bool {
	if s == nil {
		return false
	}
	if len(s.Machines) > 0 {
		return true
	}
	for _, ws := range s.Workspaces {
		if ws.Machine != "" {
			return true
		}
	}
	return false
}

// MachineInfo looks up the configured MachineView for a remote machine name.
func (s *AppState) MachineInfo(name string) (hc.MachineView, bool) {
	if s == nil || name == "" {
		return hc.MachineView{}, false
	}
	for _, mc := range s.Machines {
		if mc.Name == name {
			return mc, true
		}
	}
	return hc.MachineView{}, false
}

// MachineLabels returns the privacy-safe full and compact display labels for a machine name.
func (s *AppState) MachineLabels(name string) (fullLabel, compactLabel string) {
	if name == "" {
		return "local", "local"
	}
	mv, _ := s.MachineInfo(name)
	return FormatMachineLabel(name, mv.EffectiveTarget())
}

// MachineStateString returns a normalized connection state ("connected", "connecting", "disconnected")
// for a machine name (local is always "connected" when CoreConnected is true).
func (s *AppState) MachineStateString(name string) string {
	if name == "" {
		if s != nil && !s.CoreConnected {
			return "disconnected"
		}
		return "connected"
	}
	mv, ok := s.MachineInfo(name)
	if !ok {
		return "connected"
	}
	raw := strings.ToLower(strings.TrimSpace(mv.State))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(mv.Line))
	}
	switch {
	case raw == "connected" || raw == "ok" || raw == "live":
		return "connected"
	case raw == "unreachable" || raw == "needs_login" ||
		strings.Contains(raw, "disconnect") || strings.Contains(raw, "fail") || strings.Contains(raw, "lost") || strings.Contains(raw, "down"):
		return "disconnected"
	case strings.Contains(raw, "connect") || strings.Contains(raw, "sync"):
		return "connecting"
	case mv.Error != "" || mv.Why != "" || raw == "":
		return "disconnected"
	default:
		return raw
	}
}

// MachineOrder returns "" (local) followed by all configured remote machines and any
// additional machines referenced by open workspaces.
func (s *AppState) MachineOrder() []string {
	out := []string{""}
	seen := map[string]bool{"": true}
	if s == nil {
		return out
	}
	for _, mc := range s.Machines {
		if mc.Name != "" && !seen[mc.Name] {
			seen[mc.Name] = true
			out = append(out, mc.Name)
		}
	}
	for _, ws := range s.Workspaces {
		if ws.Machine != "" && !seen[ws.Machine] {
			seen[ws.Machine] = true
			out = append(out, ws.Machine)
		}
	}
	return out
}
