package resume

import "strings"

// herdr-core terminal label keys written by `ship resume-emit` and consumed by Layer 2 resume.
const (
	LabelAgent    = "ship.resume_agent"
	LabelID       = "ship.resume_id"
	LabelArgv     = "ship.resume_argv"
	LabelShellPID = "ship.resume_shell_pid"
	LabelOwnerPID = "ship.resume_owner_pid"
)

// AllLabelKeys lists every ship.resume_* terminal label key managed by ship-herdr.
var AllLabelKeys = [...]string{
	LabelAgent,
	LabelID,
	LabelArgv,
	LabelShellPID,
	LabelOwnerPID,
}

// HasAnyLabel reports whether labels contains any non-empty ship.resume_* entry.
func HasAnyLabel(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	for _, k := range AllLabelKeys {
		if strings.TrimSpace(labels[k]) != "" {
			return true
		}
	}
	return false
}
