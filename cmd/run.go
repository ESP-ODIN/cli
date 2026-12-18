package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ESP-ODIN/cli/internal"
	"github.com/ESP-ODIN/cli/ui"
	"github.com/spf13/cobra"
)

// unsafeNative bypasses the sandbox (debug and tests only).
var unsafeNative bool

// dryRun checks and describes a run without executing anything.
var dryRun bool

var runCmd = &cobra.Command{
	Use:   "run <nom> [args...]",
	Short: "Exécute un agent installé dans son bac à sable",
	Long: "Exécute un agent installé, isolé dans un conteneur Docker construit par odin.\n" +
		"Le conteneur n'accède qu'à ce que les permissions du manifest autorisent\n" +
		"(dossier courant, Internet) et ne reçoit que les secrets déclarés.\n" +
		"Les arguments après le nom sont transmis tels quels à l'agent ;\n" +
		"les flags d'odin se placent avant le nom.",
	Example: "  odin run changelog-agent\n  odin run --dry-run changelog-agent\n  odin run changelog-agent --un-flag-de-l-agent\n  odin run --unsafe-native changelog-agent",
	Args:    cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		os.Exit(runAgent(args[0], args[1:]))
	},
}

// runContext is what both runtimes need once the agent is validated.
type runContext struct {
	agent    internal.Agent
	agentDir string
	cwd      string
	// env holds the values handed to the agent: ODIN_*, declared secrets
	// and the LLM. secrets lists the secret names, for display.
	env     []string
	secrets []string
	llm     *internal.LLMEnv
	args    []string
}

// runAgent executes an installed agent and returns the exit code to use.
func runAgent(agentName string, extraArgs []string) int {
	reg := internal.LoadRegistry()
	agent, exists := reg.Agents[agentName]
	if !exists {
		ui.Blank()
		ui.PrintError(fmt.Sprintf("Agent '%s' non installé.", agentName))
		fmt.Println(ui.StyleMuted.Render(fmt.Sprintf("  Lancez : odin install %s", agentName)))
		ui.Blank()
		return 1
	}
	reinstall := "Réinstallez l'agent : odin install " + agentName

	agentDir, err := internal.AgentDir(agentName)
	if err != nil {
		ui.Title("run", agentName, agent.Version)
		ui.Fail("Agent", err.Error(), "Désinstallez-le : odin uninstall "+agentName)
		return 1
	}
	if info, err := os.Stat(agentDir); err != nil || !info.IsDir() {
		ui.Title("run", agentName, agent.Version)
		ui.Fail("Agent", "fichiers introuvables ("+agentDir+")", reinstall)
		return 1
	}
	agent = internal.WithLocalManifest(agent, agentDir)
	ui.Title("run", agentName, agent.Version)
	agent.Name = agentName
	if err := internal.ValidateManifest(agent); err != nil {
		ui.Fail("Manifest", err.Error(), "Cet agent est refusé par odin.")
		return 1
	}

	if strings.TrimSpace(agent.Run) == "" {
		ui.Fail("Manifest", "aucun entrypoint défini", "Le manifest odin.toml doit déclarer un champ entrypoint.", reinstall)
		return 1
	}
	ui.Check("Manifest", manifestSummary(agent))
	if !dryRun && slices.Contains(extraArgs, "--dry-run") {
		// Easy to mistake for odin's own flag, which would run nothing.
		ui.PrintWarning("--dry-run est transmis à l'agent, qui va s'exécuter. Pour simuler avec odin : odin run --dry-run " + agentName)
	}

	keys := internal.LoadKeys()
	if missing := missingKeys(agent.Requires, keys); len(missing) > 0 {
		ui.Fail("Secrets", "manquant(s) : "+strings.Join(missing, ", "),
			"Les secrets viennent uniquement de ~/.odin/keys.json, jamais de votre shell.",
			"Renseignez-les en réinstallant l'agent : odin install "+agentName)
		return 1
	}

	cwd, err := os.Getwd()
	if err != nil {
		ui.Fail("Dossier", "répertoire courant illisible : "+err.Error())
		return 1
	}

	rc := runContext{agent: agent, agentDir: agentDir, cwd: cwd, args: extraArgs}
	rc.env = []string{"ODIN_AGENT_NAME=" + agentName}
	// Only the secrets the agent declares, and only from keys.json: the
	// user's shell variables (cloud tokens...) never reach an agent.
	for _, k := range agent.Requires {
		rc.secrets = append(rc.secrets, k)
		rc.env = append(rc.env, k+"="+keys[k])
	}

	if agent.LLM {
		env, warn, err := internal.ResolveLLM(internal.LoadConfig().LLM, keys)
		if err != nil {
			var llmErr *internal.LLMError
			var hints []string
			if errors.As(err, &llmErr) {
				hints = llmErr.Hints
			}
			ui.Fail("LLM", err.Error(), hints...)
			return 1
		}
		if warn != "" {
			ui.PrintWarning(warn)
		}
		ui.Check("LLM", llmSummary(env))
		rc.llm = &env
	}

	if unsafeNative {
		return runNative(rc)
	}
	return runSandboxed(rc)
}

// runNative executes the agent directly on the machine, without isolation.
func runNative(rc runContext) int {
	ui.Blank()
	ui.DangerBox("Mode non isolé (--unsafe-native)", []ui.Row{{Values: []string{
		"L'agent s'exécute directement sur votre machine, avec vos droits :",
		"tous vos fichiers, le réseau et les variables de votre shell.",
		"Réservé au débogage : retirez --unsafe-native pour l'isoler.",
	}}})

	entrypoint := resolveInterpreter(makeAbsolute(rc.agent.Run, rc.agentDir, rc.agentDir))
	if dryRun {
		return endDryRun(entrypoint, rc.args)
	}
	command := buildCommand(entrypoint, rc.args)
	command.Dir = rc.cwd
	command.Env = append(os.Environ(), rc.env...)
	command.Env = append(command.Env, "ODIN_AGENT_DIR="+rc.agentDir, "ODIN_RUNTIME=native")
	if rc.llm != nil {
		// Last so the resolved LLM wins over any stale ODIN_LLM_* in the shell.
		command.Env = append(command.Env, rc.llm.Environ()...)
	}
	return runAndReport(command, rc.agent.Name, "")
}

// endDryRun prints the command a real run would execute, and stops there.
func endDryRun(entrypoint string, args []string) int {
	line := entrypoint
	for _, a := range args {
		line += " " + shellQuote(a)
	}
	ui.Blank()
	ui.Check("Commande", line)
	ui.Check("Simulation", "tout est prêt · rien n'a été exécuté, aucun appel au LLM")
	ui.Blank()
	return 0
}

// runAndReport frames a native run's output and prints how it ended.
func runAndReport(command *exec.Cmd, agentName, footer string) int {
	ui.OutputStart("sortie de " + agentName)
	start := time.Now()
	code, err := execAgent(command)
	ui.OutputEnd()

	elapsed := formatElapsed(time.Since(start))
	switch {
	case err != nil:
		ui.Fail("Terminé", "impossible de lancer l'agent : "+err.Error())
		return 1
	case code != 0:
		ui.Fail("Terminé", fmt.Sprintf("%s s'est arrêté avec le code %d (%s)", agentName, code, elapsed))
		return code
	}
	detail := "en " + elapsed
	if footer != "" {
		detail += " · " + footer
	}
	ui.Check("Terminé", detail)
	ui.Blank()
	return 0
}

// formatElapsed prints a duration the French way: "15,2 s".
func formatElapsed(d time.Duration) string {
	return strings.Replace(fmt.Sprintf("%.1f s", d.Seconds()), ".", ",", 1)
}

// execAgent runs command with the terminal attached and returns the agent's
// exit code; err is set only when the command could not start.
func execAgent(command *exec.Cmd) (int, error) {
	// Stream I/O so interactive and long-running agents behave like a
	// normal process.
	command.Stdin = os.Stdin
	if command.Stdout == nil {
		command.Stdout = os.Stdout
	}
	if command.Stderr == nil {
		command.Stderr = os.Stderr
	}
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

func manifestSummary(agent internal.Agent) string {
	parts := []string{"entrypoint « " + agent.Run + " »"}
	if agent.Language != "" {
		parts = append([]string{agent.Language}, parts...)
	}
	n := len(internal.KnownPermissions(agent))
	switch n {
	case 0:
		parts = append(parts, "aucune permission")
	case 1:
		parts = append(parts, "1 permission")
	default:
		parts = append(parts, fmt.Sprintf("%d permissions", n))
	}
	return strings.Join(parts, " · ")
}

func llmSummary(env internal.LLMEnv) string {
	switch env.Provider {
	case internal.ProviderOllama:
		return env.Model + " · Ollama, sur votre machine"
	case internal.ProviderOpenRouter:
		return env.Model + " · OpenRouter (cloud)"
	}
	return env.Model + " · " + env.Provider
}

// buildCommand wraps the entrypoint in the platform shell and forwards
// extraArgs without re-interpreting them (no word splitting / injection).
func buildCommand(entrypoint string, extraArgs []string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		line := entrypoint
		for _, a := range extraArgs {
			line += " " + windowsQuote(a)
		}
		return exec.Command("cmd", "/C", line)
	}
	return exec.Command("sh", shArgs(entrypoint, extraArgs)...)
}

// shArgs runs entrypoint through `sh -c '<entrypoint> "$@"' odin args...`.
func shArgs(entrypoint string, extraArgs []string) []string {
	return append([]string{"-c", entrypoint + ` "$@"`, "odin"}, extraArgs...)
}

// makeAbsolute rewrites the script referenced by the entrypoint to its
// absolute path, so the agent can run from the user's cwd. The script must
// exist in hostDir; the path written uses targetDir, which is hostDir for a
// native run and the agent's mount point in a container:
//
//	"python3 agent.py" → "python3 '/home/.../.odin/agents/foo/agent.py'"
//	"./run.sh --x"     → "/agent/run.sh --x"
//
// Only the first of the two leading tokens that names an existing file is
// rewritten; interpreters such as "python3" are left untouched.
func makeAbsolute(command, hostDir, targetDir string) string {
	fields := strings.Fields(command)
	for i := 0; i < len(fields) && i < 2; i++ {
		tok := fields[i]
		if tok == "" || strings.HasPrefix(tok, "-") || filepath.IsAbs(tok) {
			continue
		}
		if info, err := os.Stat(filepath.Join(hostDir, tok)); err == nil && !info.IsDir() {
			if targetDir == hostDir {
				fields[i] = shellQuote(filepath.Join(hostDir, tok))
			} else {
				fields[i] = posixQuote(targetDir + "/" + filepath.ToSlash(filepath.Clean(tok)))
			}
			return strings.Join(fields, " ")
		}
	}
	return command
}

// interpreterFallbacks maps interpreters commonly written in manifests to an
// alternative used when the first one is not on PATH (e.g. macOS ships
// python3 but no python).
var interpreterFallbacks = map[string]string{
	"python": "python3",
	"pip":    "pip3",
}

// lookPath is overridable in tests.
var lookPath = exec.LookPath

// resolveInterpreter swaps the entrypoint's interpreter for its fallback when
// the declared one is missing and the fallback is available.
func resolveInterpreter(entrypoint string) string {
	fields := strings.Fields(entrypoint)
	if len(fields) == 0 {
		return entrypoint
	}
	fallback, ok := interpreterFallbacks[fields[0]]
	if !ok {
		return entrypoint
	}
	if _, err := lookPath(fields[0]); err == nil {
		return entrypoint
	}
	if _, err := lookPath(fallback); err != nil {
		return entrypoint
	}
	// Replace only the leading token so quoted paths later on stay intact.
	trimmed := strings.TrimLeft(entrypoint, " \t")
	return fallback + strings.TrimPrefix(trimmed, fields[0])
}

func printLLMError(err error) {
	ui.Blank()
	ui.PrintError(err.Error())
	var llmErr *internal.LLMError
	if errors.As(err, &llmErr) {
		for _, h := range llmErr.Hints {
			fmt.Println(ui.StyleMuted.Render("  " + h))
		}
	}
	ui.Blank()
}

// missingKeys lists required secrets absent from keys.json. The shell
// environment does not count: an agent must not harvest it.
func missingKeys(required []string, keys map[string]string) []string {
	var missing []string
	for _, k := range required {
		if keys[k] == "" {
			missing = append(missing, k)
		}
	}
	return missing
}

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return windowsQuote(s)
	}
	return posixQuote(s)
}

func posixQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func windowsQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func init() {
	// Everything after the agent name belongs to the agent, including flags:
	// `odin run foo --dry-run` must not be parsed by cobra.
	runCmd.Flags().SetInterspersed(false)
	runCmd.Flags().BoolVar(&dryRun, "dry-run", false,
		"vérifie et affiche ce que l'agent pourrait faire, sans rien exécuter")
	runCmd.Flags().BoolVar(&unsafeNative, "unsafe-native", false,
		"exécute l'agent directement sur la machine, sans bac à sable (débogage uniquement)")
	rootCmd.AddCommand(runCmd)
}
