package internal

import "slices"

// Permissions an agent can request in its manifest
// (`permissions = ["read_files", ...]`). Anything not requested is denied:
// the sandbox only opens what the agent needs for its job.
const (
	PermReadFiles   = "read_files"
	PermWriteFiles  = "write_files"
	PermInternet    = "internet"
	PermExecuteCode = "execute_code"
)

// PermissionLabels describes each known permission for the user.
var PermissionLabels = map[string]string{
	PermReadFiles:   "Lire les fichiers du dossier courant",
	PermWriteFiles:  "Modifier les fichiers du dossier courant",
	PermInternet:    "Accéder à Internet",
	PermExecuteCode: "Lancer des commandes (git, scripts…) dans son conteneur",
}

// PermissionOrder is the display order of known permissions.
var PermissionOrder = []string{PermReadFiles, PermWriteFiles, PermInternet, PermExecuteCode}

type FileAccess int

const (
	FilesNone FileAccess = iota
	FilesRead
	FilesWrite
)

type NetworkAccess int

const (
	NetworkNone NetworkAccess = iota
	// NetworkLLM: the agent only declared `llm = true`. The network is open
	// because Docker cannot restrict it to one destination yet.
	NetworkLLM
	NetworkInternet
)

// Policy is what the sandbox grants an agent.
type Policy struct {
	Files   FileAccess
	Network NetworkAccess
	// Unknown lists requested permissions odin does not know; they grant
	// nothing.
	Unknown []string
}

// PolicyFor derives the sandbox policy from the manifest.
func PolicyFor(agent Agent) Policy {
	var p Policy
	for _, perm := range agent.Permissions {
		if _, ok := PermissionLabels[perm]; !ok && !slices.Contains(p.Unknown, perm) {
			p.Unknown = append(p.Unknown, perm)
		}
	}
	has := func(perm string) bool { return slices.Contains(agent.Permissions, perm) }

	switch {
	case has(PermWriteFiles):
		p.Files = FilesWrite
	case has(PermReadFiles):
		p.Files = FilesRead
	}
	switch {
	case has(PermInternet):
		p.Network = NetworkInternet
	case agent.LLM:
		p.Network = NetworkLLM
	}
	return p
}

// KnownPermissions returns the agent's known permissions in display order.
func KnownPermissions(agent Agent) []string {
	var out []string
	for _, perm := range PermissionOrder {
		if slices.Contains(agent.Permissions, perm) {
			out = append(out, perm)
		}
	}
	return out
}
