package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/state"
)

func (a *App) newWorkspaceStartDir() string {
	dir, machine := a.drawerTarget()
	if machine != "" {
		dir = ""
	}
	dir = strings.TrimSpace(dir)
	if dir != "" {
		dir = expandHomePath(dir)
		if isExistingDir(dir) {
			return filepath.Clean(dir)
		}
	}
	if a.opts.InitialCwd != "" {
		initDir := expandHomePath(strings.TrimSpace(a.opts.InitialCwd))
		if isExistingDir(initDir) {
			return filepath.Clean(initDir)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Clean(home)
	}
	return "/"
}

func (a *App) openNewWorkspaceModal() {
	startDir := a.newWorkspaceStartDir()
	query := formatDirQuery(startDir)
	m := &state.ModalState{
		Kind:  state.ModalNewWorkspace,
		Title: "New Workspace",
		Query: query,
	}
	a.refreshNewWorkspaceModal(m, true)
	a.state.Modal = m
}

func expandHomePath(raw string) string {
	if raw == "" {
		return ""
	}
	trailingSlash := len(raw) > 1 && strings.HasSuffix(raw, "/")
	if raw == "~" || raw == "~/" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if trailingSlash {
				return filepath.Clean(home) + "/"
			}
			return filepath.Clean(home)
		}
		return raw
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			joined := filepath.Join(home, raw[2:])
			if trailingSlash && joined != "/" {
				return joined + "/"
			}
			return joined
		}
	}
	return raw
}

func compactHomePath(abs string) string {
	if abs == "" {
		return ""
	}
	trailingSlash := len(abs) > 1 && strings.HasSuffix(abs, "/")
	clean := filepath.Clean(abs)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		if clean == cleanHome {
			if trailingSlash {
				return "~/"
			}
			return "~"
		}
		if strings.HasPrefix(clean, cleanHome+"/") {
			out := "~" + clean[len(cleanHome):]
			if trailingSlash {
				return out + "/"
			}
			return out
		}
	}
	if trailingSlash && clean != "/" {
		return clean + "/"
	}
	return clean
}

func formatDirQuery(abs string) string {
	comp := compactHomePath(abs)
	if comp == "" {
		return "/"
	}
	if comp == "/" || strings.HasSuffix(comp, "/") {
		return comp
	}
	return comp + "/"
}

func isExistingDir(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func dirHasGit(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func resolveNewWorkspaceQuery(raw, fallbackDir string) (browseDir, filter, targetPath string, exists bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		fb := fallbackDir
		if fb == "" {
			fb = "/"
		}
		fb = filepath.Clean(expandHomePath(fb))
		return fb, "", fb, isExistingDir(fb)
	}
	expanded := expandHomePath(trimmed)
	if !filepath.IsAbs(expanded) {
		base := fallbackDir
		if base == "" {
			base = "/"
		}
		hasSlash := strings.HasSuffix(expanded, "/")
		expanded = filepath.Join(base, expanded)
		if hasSlash && expanded != "/" {
			expanded += "/"
		}
	}

	if expanded == "/" || strings.HasSuffix(expanded, "/") {
		clean := filepath.Clean(expanded)
		return clean, "", clean, isExistingDir(clean)
	}

	clean := filepath.Clean(expanded)
	if clean == "/" {
		return "/", "", "/", isExistingDir("/")
	}
	return filepath.Dir(clean), filepath.Base(clean), clean, isExistingDir(clean)
}

func canCreateNewWorkspaceTarget(targetPath string) (bool, string) {
	if targetPath == "" || strings.ContainsRune(targetPath, 0) {
		return false, "invalid path"
	}
	clean := filepath.Clean(targetPath)
	if !filepath.IsAbs(clean) || clean == "/" {
		return false, "invalid path"
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == ".." || base == "/" {
		return false, "invalid path"
	}

	// Use Lstat (not Stat) so existing files and dangling symlinks are never treated as creatable.
	if fi, err := os.Lstat(clean); err == nil {
		if fi.IsDir() {
			return false, ""
		}
		if fi.Mode()&os.ModeSymlink != 0 && isExistingDir(clean) {
			return false, ""
		}
		return false, "not a directory"
	} else if !errors.Is(err, os.ErrNotExist) {
		// Walk up ancestors to distinguish ENOTDIR (e.g. ~/notes.txt/x) from permission errors
		// without relying on OS-specific syscall constants.
		cur := filepath.Dir(clean)
		for {
			if lfi, lerr := os.Lstat(cur); lerr == nil {
				if lfi.IsDir() || (lfi.Mode()&os.ModeSymlink != 0 && isExistingDir(cur)) {
					break
				}
				return false, "not a directory"
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
		return false, compactErrMessage(err)
	}

	// Verify the nearest existing ancestor is a directory (following valid directory symlinks).
	cur := filepath.Dir(clean)
	for {
		lfi, lerr := os.Lstat(cur)
		if lerr == nil {
			if lfi.IsDir() || (lfi.Mode()&os.ModeSymlink != 0 && isExistingDir(cur)) {
				return true, ""
			}
			return false, "not a directory"
		}
		if !errors.Is(lerr, os.ErrNotExist) {
			parent := filepath.Dir(cur)
			if parent == cur {
				return false, compactErrMessage(lerr)
			}
			cur = parent
			continue
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false, "invalid path"
		}
		cur = parent
	}
}

func newCreateDirEntry(targetPath string) state.DirPickerEntry {
	clean := filepath.Clean(targetPath)
	return state.DirPickerEntry{
		Kind: "create",
		Name: "+ Create " + compactHomePath(clean),
		Path: clean,
	}
}

func compactErrMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := state.MaskTargetIP(err.Error())
	if home, herr := os.UserHomeDir(); herr == nil && home != "" {
		cleanHome := filepath.Clean(home)
		if cleanHome != "/" {
			msg = strings.ReplaceAll(msg, cleanHome+"/", "~/")
			msg = strings.ReplaceAll(msg, cleanHome, "~")
		}
	}
	return msg
}

func (a *App) refreshNewWorkspaceModal(m *state.ModalState, resetSelection bool) {
	if m == nil {
		return
	}
	fallbackDir := a.newWorkspaceStartDir()
	browseDir, filter, targetPath, exists := resolveNewWorkspaceQuery(m.Query, fallbackDir)
	m.DirBrowsePath = browseDir
	m.DirFilter = filter
	m.DirExists = exists
	m.DirError = ""

	canCreate := false
	createBlockReason := ""
	if !exists {
		trimmedQuery := strings.TrimSpace(m.Query)
		if strings.ContainsRune(m.Query, 0) {
			createBlockReason = "invalid path"
		} else if strings.HasPrefix(trimmedQuery, "~") && trimmedQuery != "~" && !strings.HasPrefix(trimmedQuery, "~/") {
			createBlockReason = "~user paths not supported"
		} else {
			canCreate, createBlockReason = canCreateNewWorkspaceTarget(targetPath)
		}
	}

	dirEntries, err := os.ReadDir(browseDir)
	if err != nil {
		if canCreate {
			m.DirEntries = []state.DirPickerEntry{newCreateDirEntry(targetPath)}
			m.Selected = 0
			m.Scroll = 0
			return
		}
		m.DirEntries = nil
		if createBlockReason != "" {
			m.DirError = createBlockReason
		} else if !isExistingDir(browseDir) {
			m.DirError = "folder not found"
		} else {
			m.DirError = compactErrMessage(err)
		}
		m.Selected = 0
		m.Scroll = 0
		return
	}

	showHidden := m.DirShowHidden || strings.HasPrefix(filter, ".")
	lowerFilter := strings.ToLower(filter)

	var prefixMatches []state.DirPickerEntry
	var subMatches []state.DirPickerEntry
	for _, de := range dirEntries {
		name := de.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(browseDir, name)
		isDir := de.IsDir()
		if !isDir && de.Type()&os.ModeSymlink != 0 {
			if fi, statErr := os.Stat(fullPath); statErr == nil && fi.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		entry := state.DirPickerEntry{
			Kind:  "dir",
			Name:  name,
			Path:  fullPath,
			IsGit: dirHasGit(fullPath),
		}
		if lowerFilter == "" {
			prefixMatches = append(prefixMatches, entry)
			continue
		}
		lowerName := strings.ToLower(name)
		if strings.HasPrefix(lowerName, lowerFilter) {
			prefixMatches = append(prefixMatches, entry)
		} else if strings.Contains(lowerName, lowerFilter) {
			subMatches = append(subMatches, entry)
		}
	}

	sort.Slice(prefixMatches, func(i, j int) bool {
		return strings.ToLower(prefixMatches[i].Name) < strings.ToLower(prefixMatches[j].Name)
	})
	sort.Slice(subMatches, func(i, j int) bool {
		return strings.ToLower(subMatches[i].Name) < strings.ToLower(subMatches[j].Name)
	})
	children := append(prefixMatches, subMatches...)
	if len(children) > 0 {
		children[len(children)-1].IsLast = true
	}

	entries := make([]state.DirPickerEntry, 0, len(children)+3)
	if filter == "" {
		entries = append(entries, state.DirPickerEntry{
			Kind:  "current",
			Name:  compactHomePath(browseDir),
			Path:  browseDir,
			IsGit: dirHasGit(browseDir),
		})
		parent := filepath.Dir(browseDir)
		if parent != browseDir {
			entries = append(entries, state.DirPickerEntry{
				Kind: "parent",
				Name: "..",
				Path: parent,
			})
		}
	}
	entries = append(entries, children...)
	if canCreate {
		entries = append(entries, newCreateDirEntry(targetPath))
	} else if len(entries) == 0 && createBlockReason != "" {
		m.DirError = createBlockReason
	}

	m.DirEntries = entries
	if resetSelection || m.Selected < 0 || m.Selected >= len(entries) {
		m.Selected = 0
		m.Scroll = 0
	}
}

func (a *App) newWorkspaceGoParent(m *state.ModalState) {
	if m == nil {
		return
	}
	base := m.DirBrowsePath
	if base == "" {
		base = a.newWorkspaceStartDir()
	}
	// If typing a partial filter inside browseDir, jump to browseDir's parent cleanly.
	parent := filepath.Dir(filepath.Clean(base))
	m.Query = formatDirQuery(parent)
	a.refreshNewWorkspaceModal(m, true)
}

func (a *App) newWorkspaceGoHome(m *state.ModalState) {
	if m == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/"
	}
	m.Query = formatDirQuery(home)
	a.refreshNewWorkspaceModal(m, true)
}

func (a *App) newWorkspaceDrillInto(m *state.ModalState, path string) {
	if m == nil || path == "" {
		return
	}
	m.Query = formatDirQuery(path)
	a.refreshNewWorkspaceModal(m, true)
}

func (a *App) newWorkspaceDeletePathSegment(m *state.ModalState) {
	if m == nil || m.Query == "" {
		return
	}
	q := m.Query
	if len(q) > 1 && strings.HasSuffix(q, "/") {
		q = q[:len(q)-1]
	}
	if idx := strings.LastIndexByte(q, '/'); idx >= 0 {
		m.Query = q[:idx+1]
	} else {
		m.Query = ""
	}
	a.refreshNewWorkspaceModal(m, true)
}

func (a *App) newWorkspaceTabComplete(m *state.ModalState) {
	if m == nil || len(m.DirEntries) == 0 {
		return
	}
	// When typing a partial folder name and multiple dirs share a longer common prefix,
	// complete that common prefix first (shell-style Tab completion). Prefer prefix-matching
	// dirs so an unrelated substring match (e.g. "my-ship" alongside "ship-cli"/"ship-herdr")
	// cannot collapse the shared prefix to "".
	if m.DirFilter != "" {
		lowerFilter := strings.ToLower(m.DirFilter)
		var prefixNames, allNames []string
		for _, e := range m.DirEntries {
			if e.Kind != "dir" {
				continue
			}
			allNames = append(allNames, e.Name)
			if strings.HasPrefix(strings.ToLower(e.Name), lowerFilter) {
				prefixNames = append(prefixNames, e.Name)
			}
		}
		var candidates []string
		if len(prefixNames) >= 2 {
			candidates = prefixNames
		} else if len(prefixNames) == 0 && len(allNames) >= 2 {
			candidates = allNames
		}
		if len(candidates) >= 2 {
			if lcp := longestCommonPrefixFold(candidates); utf8.RuneCountInString(lcp) > utf8.RuneCountInString(m.DirFilter) {
				base := formatDirQuery(m.DirBrowsePath)
				m.Query = base + lcp
				a.refreshNewWorkspaceModal(m, true)
				return
			}
		}
	}

	idx := m.Selected
	if idx < 0 || idx >= len(m.DirEntries) {
		idx = 0
	}
	sel := m.DirEntries[idx]
	switch sel.Kind {
	case "dir", "parent":
		a.newWorkspaceDrillInto(m, sel.Path)
	case "current":
		// Tab on "current" selects the first subfolder (or drills straight in if there is only one).
		var dirs []int
		for i, e := range m.DirEntries {
			if e.Kind == "dir" {
				dirs = append(dirs, i)
			}
		}
		if len(dirs) == 1 {
			a.newWorkspaceDrillInto(m, m.DirEntries[dirs[0]].Path)
		} else if len(dirs) > 1 {
			m.Selected = dirs[0]
		}
	}
}

func longestCommonPrefixFold(names []string) string {
	if len(names) == 0 {
		return ""
	}
	first := []rune(names[0])
	firstLower := []rune(strings.ToLower(names[0]))
	prefixLen := len(first)
	for _, name := range names[1:] {
		other := []rune(strings.ToLower(name))
		if len(other) < prefixLen {
			prefixLen = len(other)
		}
		for i := 0; i < prefixLen; i++ {
			if firstLower[i] != other[i] {
				prefixLen = i
				break
			}
		}
		if prefixLen == 0 {
			return ""
		}
	}
	return string(first[:prefixLen])
}

func (a *App) confirmNewWorkspaceModal(ctx context.Context, m *state.ModalState, preferBrowseDir bool) {
	if m == nil {
		return
	}
	fallbackDir := a.newWorkspaceStartDir()
	browseDir, filter, targetPath, exists := resolveNewWorkspaceQuery(m.Query, fallbackDir)

	chosen := targetPath
	if !preferBrowseDir && len(m.DirEntries) > 0 && m.Selected >= 0 && m.Selected < len(m.DirEntries) {
		sel := m.DirEntries[m.Selected]
		switch sel.Kind {
		case "parent":
			a.newWorkspaceDrillInto(m, sel.Path)
			return
		case "create":
			// User project folders intentionally use 0o755 (umask applies, matching `mkdir -p`);
			// the 0o600/0o700 private-write rule applies to config/cache/runtime files, not project dirs.
			// #nosec G301 -- user-facing project workspace directory uses 0755 (subject to umask)
			if err := os.MkdirAll(sel.Path, 0o755); err != nil {
				a.reportRuntimeError("workspace", "Cannot create folder: "+compactErrMessage(err), err, 3000*time.Millisecond)
				return
			}
			if !isExistingDir(sel.Path) {
				a.state.SetToast("Cannot create folder: not a directory", true, 3000*time.Millisecond)
				return
			}
			a.state.Modal = nil
			a.createWorkspace(ctx, sel.Path, "")
			return
		case "dir":
			chosen = sel.Path
			exists = isExistingDir(chosen)
		case "current":
			chosen = sel.Path
			exists = isExistingDir(chosen)
		}
	} else if preferBrowseDir {
		if exists {
			chosen = targetPath
		} else if filter != "" && len(m.DirEntries) > 0 && m.Selected >= 0 && m.Selected < len(m.DirEntries) && m.DirEntries[m.Selected].Kind == "dir" {
			chosen = m.DirEntries[m.Selected].Path
			exists = isExistingDir(chosen)
		} else if filter == "" && isExistingDir(browseDir) {
			chosen = browseDir
			exists = true
		}
	}

	if !exists || !isExistingDir(chosen) {
		hasCreate := false
		for _, e := range m.DirEntries {
			if e.Kind == "create" {
				hasCreate = true
				break
			}
		}
		if hasCreate {
			a.state.SetToast("Directory not found — select + Create to make it", true, 3000*time.Millisecond)
		} else if m.DirError == "not a directory" {
			a.state.SetToast("Not a directory: "+compactHomePath(chosen), true, 2500*time.Millisecond)
		} else {
			a.state.SetToast("Directory not found: "+compactHomePath(chosen), true, 2500*time.Millisecond)
		}
		return
	}

	a.state.Modal = nil
	a.createWorkspace(ctx, chosen, "")
}

func (a *App) handleNewWorkspaceModalKey(ctx context.Context, m *state.ModalState, ev *tcell.EventKey) {
	n := len(m.DirEntries)
	switch ev.Key() {
	case tcell.KeyEscape:
		a.state.Modal = nil
	case tcell.KeyUp, tcell.KeyCtrlP:
		if n > 0 {
			m.Selected = (m.Selected - 1 + n) % n
		}
	case tcell.KeyDown, tcell.KeyCtrlN:
		if n > 0 {
			m.Selected = (m.Selected + 1) % n
		}
	case tcell.KeyPgUp:
		if n > 0 {
			m.Selected -= 8
			if m.Selected < 0 {
				m.Selected = 0
			}
		}
	case tcell.KeyPgDn:
		if n > 0 {
			m.Selected += 8
			if m.Selected >= n {
				m.Selected = n - 1
			}
		}
	case tcell.KeyTab:
		a.newWorkspaceTabComplete(m)
	case tcell.KeyRight:
		if n > 0 && m.Selected >= 0 && m.Selected < n {
			sel := m.DirEntries[m.Selected]
			if sel.Kind == "dir" || sel.Kind == "parent" {
				a.newWorkspaceDrillInto(m, sel.Path)
			}
		}
	case tcell.KeyLeft, tcell.KeyBacktab:
		a.newWorkspaceGoParent(m)
	case tcell.KeyCtrlW:
		a.newWorkspaceDeletePathSegment(m)
	case tcell.KeyCtrlU:
		m.Query = ""
		a.refreshNewWorkspaceModal(m, true)
	case tcell.KeyCtrlH:
		m.DirShowHidden = !m.DirShowHidden
		a.refreshNewWorkspaceModal(m, false)
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		runes := []rune(m.Query)
		if len(runes) > 0 {
			m.Query = string(runes[:len(runes)-1])
			a.refreshNewWorkspaceModal(m, true)
		}
	case tcell.KeyEnter:
		a.confirmNewWorkspaceModal(ctx, m, false)
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModAlt != 0 && ev.Rune() == '.' {
			m.DirShowHidden = !m.DirShowHidden
			a.refreshNewWorkspaceModal(m, false)
			return
		}
		m.Query += string(ev.Rune())
		a.refreshNewWorkspaceModal(m, true)
	}
}
