package cmd

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ESP-ODIN/cli/internal"
	"github.com/ESP-ODIN/cli/ui"
)

func dockerHints() []string {
	return []string{
		"Démarrez Docker Desktop (ou OrbStack / le service docker).",
		"Pas encore installé ? https://docs.docker.com/get-docker/",
		"Les agents odin tournent toujours isolés : sans Docker, pas d'exécution.",
	}
}

// ensureImage builds the agent's sandbox image when its code or dependencies
// changed, and returns its tag. Failures are already printed.
func ensureImage(agent internal.Agent, agentDir string) (string, bool) {
	lang, err := internal.AgentLanguage(agent, agentDir)
	if err != nil {
		ui.Fail("Image", err.Error())
		return "", false
	}
	buildCtx, hash, err := internal.BuildContext(agentDir, lang)
	if err != nil {
		ui.Fail("Image", err.Error())
		return "", false
	}
	image := internal.AgentImage(agent.Name, hash)
	if internal.DockerImageExists(image) {
		ui.Check("Image", image+" · à jour")
		return image, true
	}
	if dryRun {
		// Building runs the dependencies' install scripts: not in a dry run.
		ui.Check("Image", image+" · sera construite au premier run")
		return image, true
	}

	start := time.Now()
	err = ui.RunWithSpinner("Construction de l'image isolée ("+lang+" + dépendances)…", func() error {
		return internal.BuildImage(buildCtx, image)
	})
	if err != nil {
		ui.Fail("Image", "construction impossible", strings.Split(err.Error(), "\n")...)
		return "", false
	}
	ui.Check("Image", fmt.Sprintf("%s · construite en %.0f s", image, time.Since(start).Seconds()))
	return image, true
}

// runSandboxed runs the agent in its container with the permissions its
// manifest declares.
func runSandboxed(rc runContext) int {
	version, err := internal.DockerAvailable()
	if err != nil {
		ui.Fail("Docker", err.Error(), dockerHints()...)
		return 1
	}
	ui.Check("Docker", "démon "+version)

	image, ok := ensureImage(rc.agent, rc.agentDir)
	if !ok {
		return 1
	}

	policy := internal.PolicyFor(rc.agent)
	if policy.Files != internal.FilesNone {
		if err := internal.CheckWorkdir(rc.cwd); err != nil {
			ui.Fail("Dossier", err.Error(), "Placez-vous dans le dossier du projet sur lequel l'agent doit travailler.")
			return 1
		}
	}
	var protected []string
	if policy.Files == internal.FilesWrite {
		protected = internal.ProtectedPaths(rc.cwd)
	}

	entrypoint := makeAbsolute(rc.agent.Run, rc.agentDir, internal.AgentMount)
	if dryRun {
		ui.Blank()
		ui.SandboxBox("Bac à sable · "+rc.agent.Name, sandboxRows(rc, policy, protected))
		return endDryRun(entrypoint, rc.args)
	}

	env := append([]string{}, rc.env...)
	env = append(env, "ODIN_RUNTIME=docker", "ODIN_AGENT_DIR="+internal.AgentMount)
	if rc.llm != nil {
		llm := *rc.llm
		// localhost in a container is the container: reach the host instead.
		llm.BaseURL = internal.ContainerURL(llm.BaseURL)
		env = append(env, llm.Environ()...)
	}

	if w := ui.TermWidth(); w > 0 {
		// The agent's output is drawn inside the sandbox frame.
		env = append(env, fmt.Sprintf("COLUMNS=%d", max(20, w-4)))
	}

	name := internal.ContainerName(rc.agent.Name)
	args := internal.SandboxArgs(internal.SandboxSpec{
		Image:   image,
		Name:    name,
		Policy:  policy,
		HostDir: rc.cwd,
		Env:     envNames(env),
		Command: append([]string{"sh"}, shArgs(entrypoint, rc.args)...),
		// No TTY: stdout and stderr must stay separate streams.
		TTY:      false,
		ReadOnly: protected,
	})

	command := exec.Command("docker", args...)
	// Values travel through the docker client's environment (`-e NAME`), so
	// secrets never show up in the process list.
	command.Env = append(os.Environ(), env...)

	// The agent's progress (stderr) is drawn live inside the sandbox frame;
	// its result (stdout) is printed plainly once the container is gone.
	ui.Blank()
	frame := ui.OpenSandbox("Bac à sable · "+rc.agent.Name, sandboxRows(rc, policy, protected))
	frame.Section(ui.StyleHeader.Render("▶ " + rc.agent.Name + " travaille dans le conteneur"))
	result := &cappedBuffer{max: maxResultSize}
	command.Stdout = result
	command.Stderr = frame
	start := time.Now()
	code, err := execAgent(command)
	elapsed := formatElapsed(time.Since(start))
	if frame.Empty() {
		frame.Note("aucun message de progression")
	}

	title := ui.StyleHeader.Render("🗑  Session sandbox supprimée")
	lines := []string{"conteneur " + name + " détruit, rien ne reste sur votre machine"}
	if !internal.ContainerGone(name) {
		title = ui.StyleError.Render("⚠  Conteneur encore présent")
		lines = []string{"supprimez-le : docker rm -f " + name}
	} else if policy.Files == internal.FilesWrite {
		lines = append(lines, "seul "+displayPath(rc.cwd)+" a pu être modifié")
	} else {
		lines = append(lines, "aucun de vos fichiers n'a été modifié")
	}

	if s := usageSummary(rc)(); s != "" {
		lines = append(lines, s)
	}

	switch {
	case err != nil:
		frame.Close(title, lines, false, "impossible de lancer l'agent : "+err.Error())
		code = 1
	case code != 0:
		frame.Close(title, lines, false, fmt.Sprintf("%s s'est arrêté avec le code %d (%s)", rc.agent.Name, code, elapsed))
	default:
		frame.Close(title, lines, true, "Terminé en "+elapsed)
	}
	warnBudget(rc)
	printResult(rc.agent.Name, result)
	ui.Blank()
	return code
}

// maxResultSize caps the agent's result kept in memory.
const maxResultSize = 8 << 20

// cappedBuffer keeps the first max bytes written to it.
type cappedBuffer struct {
	bytes.Buffer
	max       int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); len(p) > room {
		b.truncated = true
		b.Buffer.Write(p[:max(0, room)])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// printResult shows what the agent wrote on stdout, outside the sandbox
// frame: it is the answer the user ran the agent for.
func printResult(agentName string, result *cappedBuffer) {
	if result.Len() == 0 {
		return
	}
	ui.OutputStart("résultat de " + agentName)
	out := result.Bytes()
	_, _ = os.Stdout.Write(out)
	if out[len(out)-1] != '\n' {
		fmt.Println()
	}
	if result.truncated {
		ui.PrintWarning(fmt.Sprintf("Résultat tronqué à %d Mo.", maxResultSize>>20))
	}
	ui.OutputEnd()
}

// sandboxRows describes what the agent can reach, in the user's words.
func sandboxRows(rc runContext, p internal.Policy, protected []string) []ui.Row {
	var rows []ui.Row

	switch p.Files {
	case internal.FilesWrite:
		values := []string{displayPath(rc.cwd) + " · lecture + écriture"}
		if len(protected) > 0 {
			var names []string
			for _, path := range protected {
				if rel, err := filepath.Rel(rc.cwd, path); err == nil {
					names = append(names, rel)
				}
			}
			values = append(values, strings.Join(names, ", ")+" protégé (lecture seule)")
		}
		values = append(values, "rien d'autre de votre machine")
		rows = append(rows, ui.Row{Label: "Fichiers", Values: values})
	case internal.FilesRead:
		rows = append(rows, ui.Row{Label: "Fichiers", Values: []string{displayPath(rc.cwd) + " · lecture seule", "rien d'autre de votre machine"}})
	default:
		rows = append(rows, ui.Row{Label: "Fichiers", Values: []string{"aucun accès à vos fichiers"}})
	}

	switch p.Network {
	case internal.NetworkInternet:
		rows = append(rows, ui.Row{Label: "Réseau", Values: []string{"Internet autorisé (permission internet)"}})
	case internal.NetworkLLM:
		rows = append(rows, ui.Row{Label: "Réseau", Values: []string{"ouvert pour joindre le LLM", "!pas encore restreint au seul LLM"}})
	default:
		rows = append(rows, ui.Row{Label: "Réseau", Values: []string{"coupé"}})
	}

	if rc.llm != nil {
		target := "OpenRouter"
		if rc.llm.Provider == internal.ProviderOllama {
			target = "Ollama sur votre machine"
		}
		rows = append(rows, ui.Row{Label: "LLM", Values: []string{
			rc.llm.Model + " via " + target,
			budgetSummary(rc.budget, rc.llm.Provider),
		}})
	}

	secrets := append([]string{}, rc.secrets...)
	if len(secrets) == 0 {
		rows = append(rows, ui.Row{Label: "Secrets", Values: []string{"aucun"}})
	} else {
		rows = append(rows, ui.Row{Label: "Secrets", Values: []string{strings.Join(secrets, ", ") + " · rien d'autre", "venus de ~/.odin/keys.json, jamais de votre shell"}})
	}

	if rc.llm != nil && rc.llm.Provider == internal.ProviderOpenRouter {
		rows[len(rows)-1].Values = append(rows[len(rows)-1].Values, "clé OpenRouter gardée par odin, jamais transmise")
	}

	rows = append(rows, ui.Row{Label: "Système", Values: []string{
		"aucun privilège · système en lecture seule",
		fmt.Sprintf("%s CPU · %so RAM · %s processus max", internal.SandboxCPUs, strings.ToUpper(internal.SandboxMemory), internal.SandboxPids),
		"conteneur détruit à la fin du run",
	}})

	if len(p.Unknown) > 0 {
		rows = append(rows, ui.Row{Label: "Ignoré", Values: []string{"!permissions inconnues : " + strings.Join(p.Unknown, ", ")}})
	}
	return rows
}

// envNames returns the variable names of KEY=VALUE pairs, deduplicated.
func envNames(env []string) []string {
	seen := map[string]bool{}
	var names []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

// displayPath shortens a directory for the sandbox box:
// "~/…/projects/repo" rather than a path wider than the terminal.
func displayPath(p string) string {
	p = tildePath(p)
	const maxLen = 40
	if len([]rune(p)) <= maxLen {
		return p
	}
	parts := strings.Split(p, string(os.PathSeparator))
	if len(parts) <= 3 {
		return p
	}
	head := parts[0]
	if head == "" {
		head = string(os.PathSeparator) + parts[1]
	}
	return head + string(os.PathSeparator) + "…" + string(os.PathSeparator) + strings.Join(parts[len(parts)-2:], string(os.PathSeparator))
}

func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(p, home); ok && (rest == "" || strings.HasPrefix(rest, string(os.PathSeparator))) {
			return "~" + rest
		}
	}
	return p
}
