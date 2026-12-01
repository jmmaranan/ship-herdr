package state

import (
	"strings"
	"testing"

	"github.com/jmmaranan/ship-herdr/internal/hc"
)

func TestMaskIPv4AndFormatMachineLabel(t *testing.T) {
	m1, ok := MaskIPv4("jm@100.64.12.46:22")
	if !ok {
		t.Fatalf("expected IPv4 match")
	}
	if !strings.HasSuffix(m1, ".46") || len(m1) != 7 {
		t.Fatalf("expected <4hex>.46 format, got %q", m1)
	}
	// Deterministic across calls, distinct across subnets with the same last octet.
	m1Again, _ := MaskIPv4("100.64.12.46")
	if m1Again != m1 {
		t.Fatalf("expected deterministic mask: %q vs %q", m1, m1Again)
	}
	mOther, _ := MaskIPv4("192.168.1.46")
	if mOther == m1 || !strings.HasSuffix(mOther, ".46") {
		t.Fatalf("expected distinct hash for different subnet ending in .46: %q vs %q", mOther, m1)
	}
	if _, ok := MaskIPv4("macbook.local"); ok {
		t.Fatalf("expected no IPv4 match for hostname")
	}

	if got := MaskTargetIP("jm@100.64.12.46:22"); got != "jm@"+m1+":22" {
		t.Fatalf("MaskTargetIP = %q, want %q", got, "jm@"+m1+":22")
	}
	mSrc, _ := MaskIPv4("100.64.12.1")
	multiErr := "dial tcp 100.64.12.1:51234->100.64.12.46:22: i/o timeout"
	gotMulti := MaskTargetIP(multiErr)
	wantMulti := "dial tcp " + mSrc + ":51234->" + m1 + ":22: i/o timeout"
	if gotMulti != wantMulti {
		t.Fatalf("MaskTargetIP(multi-IP) = %q, want %q", gotMulti, wantMulti)
	}

	full, compact := FormatMachineLabel("macos", "jm@100.64.12.46")
	if full != "macos · "+m1 || compact != m1 {
		t.Fatalf("FormatMachineLabel(alias+ip) = (%q, %q), want (%q, %q)", full, compact, "macos · "+m1, m1)
	}
	fullIP, compactIP := FormatMachineLabel("100.64.12.46", "100.64.12.46")
	if fullIP != m1 || compactIP != m1 {
		t.Fatalf("FormatMachineLabel(raw ip) = (%q, %q), want (%q, %q)", fullIP, compactIP, m1, m1)
	}
	fullHost, compactHost := FormatMachineLabel("vps", "box.example.com")
	if fullHost != "vps" || compactHost != "vps" {
		t.Fatalf("FormatMachineLabel(hostname) = (%q, %q), want (vps, vps)", fullHost, compactHost)
	}
	fullLoc, compactLoc := FormatMachineLabel("", "")
	if fullLoc != "local" || compactLoc != "local" {
		t.Fatalf("FormatMachineLabel(local) = (%q, %q)", fullLoc, compactLoc)
	}
}

func TestSpacesAndHerdMachineGrouping(t *testing.T) {
	st := NewAppState()
	st.CoreConnected = true
	st.Terminals["t1"] = &hc.Terminal{Address: "t1", State: "live", Cwd: "/srv/local", Foreground: &hc.Foreground{Name: "claude"}}
	st.AddWorkspace("local-app", "/srv/local", "", "t1")

	// 1. Local-only: SPACES stays flat with zero machine headers.
	flatRows := st.SidebarSpaceRows()
	if len(flatRows) != 1 || flatRows[0].Kind != SidebarSpaceRowWorkspace || flatRows[0].Grouped {
		t.Fatalf("expected flat SPACES when local-only, got %+v", flatRows)
	}

	// 2. Add configured remote machines (one with a workspace, one disconnected with 0 workspaces).
	st.Machines = []hc.MachineView{
		{Name: "macos", Target: "jm@100.64.12.46", State: "connected"},
		{Name: "vps", Target: "root@10.0.0.18", State: "disconnected"},
	}
	st.Terminals["macos/t2"] = &hc.Terminal{Address: "macos/t2", State: "live", Cwd: "/Users/jm/code", Foreground: &hc.Foreground{Name: "gemini"}}
	st.AddWorkspace("mac-app", "/Users/jm/code", "macos", "macos/t2")

	grouped := st.SidebarSpaceRows()
	// Expected: [LOCAL header, local-app, macos header, mac-app, vps header]
	if len(grouped) != 5 {
		t.Fatalf("expected 5 machine-grouped SPACES rows, got %d: %+v", len(grouped), grouped)
	}
	if grouped[0].Kind != SidebarSpaceRowMachineHeader || grouped[0].MachineTitle != "LOCAL" || grouped[0].MachineCount != 1 {
		t.Fatalf("row 0 unexpected: %+v", grouped[0])
	}
	if grouped[1].Kind != SidebarSpaceRowWorkspace || grouped[1].WorkspaceIdx != 0 || !grouped[1].Grouped {
		t.Fatalf("row 1 unexpected: %+v", grouped[1])
	}
	if grouped[2].Kind != SidebarSpaceRowMachineHeader || !strings.HasPrefix(grouped[2].MachineTitle, "macos · ") || !strings.HasSuffix(grouped[2].MachineTitle, ".46") || grouped[2].MachineState != "connected" {
		t.Fatalf("row 2 unexpected: %+v", grouped[2])
	}
	if grouped[4].Kind != SidebarSpaceRowMachineHeader || grouped[4].MachineCount != 0 || grouped[4].MachineState != "disconnected" {
		t.Fatalf("row 4 unexpected: %+v", grouped[4])
	}

	// 3. Collapsing macos hides its workspace row.
	st.ToggleSidebarGroupCollapse(SpaceMachineGroupKey("macos"))
	collapsed := st.SidebarSpaceRows()
	if len(collapsed) != 4 {
		t.Fatalf("expected 4 rows after collapsing macos, got %d: %+v", len(collapsed), collapsed)
	}

	// 4. HERD CycleSidebarGroupBy includes "machine" and groups entries under LOCAL / remote headers.
	if got := st.CycleSidebarGroupBy(); got != "agent" {
		t.Fatalf("cycle 1 = %q, want agent", got)
	}
	if got := st.CycleSidebarGroupBy(); got != "machine" {
		t.Fatalf("cycle 2 = %q, want machine", got)
	}
	herdRows, _ := st.SidebarLowerRows()
	if len(herdRows) != 4 {
		t.Fatalf("expected 4 HERD rows in machine mode (LOCAL hdr + t1 + macos hdr + t2), got %d: %+v", len(herdRows), herdRows)
	}
	if herdRows[0].Kind != SidebarRowGroupHeader || herdRows[0].GroupTitle != "LOCAL" {
		t.Fatalf("expected LOCAL group first in HERD machine mode, got %+v", herdRows[0])
	}
	if herdRows[2].Kind != SidebarRowGroupHeader || !strings.HasPrefix(herdRows[2].GroupTitle, "macos · ") || !strings.HasSuffix(herdRows[2].GroupTitle, ".46") {
		t.Fatalf("expected macos masked group in HERD machine mode, got %+v", herdRows[2])
	}
	if got := st.CycleSidebarGroupBy(); got != "none" {
		t.Fatalf("cycle 3 = %q, want none", got)
	}
	if got := st.CycleSidebarGroupBy(); got != "type" {
		t.Fatalf("cycle 4 = %q, want type", got)
	}

	// 5. hc OpenRPC machine states: unreachable / needs_login map to disconnected; connecting stays connecting even with prior Why.
	st.Machines = []hc.MachineView{
		{Name: "m-unreach", State: "unreachable", Why: "connection refused"},
		{Name: "m-login", State: "needs_login"},
		{Name: "m-dial", State: "connecting", Why: "previous timeout"},
		{Name: "m-ok", State: "connected"},
	}
	for name, want := range map[string]string{
		"m-unreach": "disconnected",
		"m-login":   "disconnected",
		"m-dial":    "connecting",
		"m-ok":      "connected",
	} {
		if got := st.MachineStateString(name); got != want {
			t.Errorf("MachineStateString(%q) = %q, want %q", name, got, want)
		}
	}

	// 6. EffectiveTarget falls back to Host when Target is empty.
	st.Machines = append(st.Machines, hc.MachineView{Name: "mac-hostonly", Host: "100.64.12.46", State: "connected"})
	m46, _ := MaskIPv4("100.64.12.46")
	if full, comp := st.MachineLabels("mac-hostonly"); full != "mac-hostonly · "+m46 || comp != m46 {
		t.Errorf("MachineLabels(Host fallback) = (%q, %q), want (%q, %q)", full, comp, "mac-hostonly · "+m46, m46)
	}

	// 7. Workspace fallback name, TabDisplayName, Navigator, and PaneTransfer mask raw IPv4s while preserving RPC TerminalAddr.
	rawIP := "192.168.1.46"
	maskedIP, _ := MaskIPv4(rawIP)
	addr := rawIP + "/t9"
	st.Terminals[addr] = &hc.Terminal{
		Address: addr,
		State:   "live",
		Title:   "Deploy to " + rawIP,
		Argv:    []string{"claude"},
	}
	wsIP, tabIP, _ := st.AddWorkspace("", "", rawIP, addr)
	if wsIP.Name != maskedIP {
		t.Errorf("fallback remote workspace name = %q, want %q", wsIP.Name, maskedIP)
	}
	if gotTab := st.TabDisplayName(tabIP); strings.Contains(gotTab, rawIP) || !strings.Contains(gotTab, maskedIP) {
		t.Errorf("TabDisplayName leaked raw IP: %q", gotTab)
	}
	for _, it := range st.BuildNavigatorItems("") {
		if strings.Contains(it.Label, rawIP) || strings.Contains(it.Sublabel, rawIP) {
			t.Errorf("NavigatorItem leaked raw IP: label=%q sublabel=%q", it.Label, it.Sublabel)
		}
	}
	for _, it := range st.BuildPaneTransferItems("join", "") {
		if strings.Contains(it.Label, rawIP) || strings.Contains(it.Sublabel, rawIP) {
			t.Errorf("PaneTransferItem(join) leaked raw IP: label=%q sublabel=%q", it.Label, it.Sublabel)
		}
	}
	for _, it := range st.BuildPaneTransferItems("move", "") {
		if strings.Contains(it.Label, rawIP) || strings.Contains(it.Sublabel, rawIP) {
			t.Errorf("PaneTransferItem(move) leaked raw IP: label=%q sublabel=%q", it.Label, it.Sublabel)
		}
	}
}
