package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/ESP-ODIN/cli/internal"
	"github.com/ESP-ODIN/cli/ui"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

var (
	installRepo  string
	installYes   bool
	installForce bool
)

var installCmd = &cobra.Command{
	Use:   "install [nom[@version]]",
	Short: "Installe un agent depuis le registry",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		input := args[0]
		name, version := parseNameVersion(input)

		ui.Blank()
		fmt.Printf("  %s %s\n",
			ui.StyleHeader.Render("Installation de"),
			ui.StyleAccent.Render(input),
		)
		ui.Blank()

		var agent internal.Agent
		var err error
		if installRepo != "" {
			// Bypass the registry: default branch, nothing pinned, the manifest
			// shipped in the code describes the agent.
			ownerRepo, subdir, perr := internal.ParseRepoSpec(installRepo)
			if perr != nil {
				ui.PrintError(perr.Error())
				ui.Blank()
				return
			}
			agent = internal.Agent{
				Name: name,
				Repo: ownerRepo,
				Source: &internal.AgentSource{
					URL:    internal.GitHubArchiveURL(ownerRepo),
					Subdir: subdir,
				},
			}
		} else {
			err = ui.RunWithSpinner("Récupération depuis le registry...", func() error {
				var err error
				agent, err = internal.FetchPackage(name, version)
				return err
			})
			if err != nil {
				ui.PrintError(err.Error())
				ui.Blank()
				return
			}
			if agent.Source == nil {
				ui.PrintError(fmt.Sprintf("%s@%s n'a pas encore de code publié dans le registry : rien à installer.", agent.Name, agent.Version))
				ui.Blank()
				return
			}
		}

		// The name becomes a directory on the host: validate it before any
		// file operation.
		agentDir, err := internal.AgentDir(agent.Name)
		if err != nil {
			ui.PrintError("Agent refusé : " + err.Error())
			ui.Blank()
			return
		}

		prev, installed := internal.LoadRegistry().Agents[agent.Name]
		upToDate, note := reinstallState(prev, installed, agent, isDir(agentDir))
		if upToDate && !installForce {
			ui.Check("Installé", fmt.Sprintf("%s %s est déjà installé et à jour", agent.Name, agent.Version))
			fmt.Println(ui.StyleMuted.Render("    Pour le réinstaller quand même : odin install --force " + input))
			ui.Blank()
			return
		}
		if upToDate {
			note = "Déjà à jour : réinstallation forcée (--force)."
		}
		if note != "" {
			fmt.Println(ui.StyleMuted.Render("  " + note))
		}

		// Downloaded aside first: a refused install leaves the current one intact.
		staging := agentDir + ".new"
		defer func() { _ = os.RemoveAll(staging) }() // nettoyage best-effort, déjà renommé si accepté
		err = ui.RunWithSpinner("Téléchargement de l'agent...", func() error {
			_ = os.RemoveAll(staging) // reste d'une install interrompue ; absent = OK
			if err := os.MkdirAll(staging, 0o755); err != nil {
				return err
			}
			return internal.DownloadAgent(*agent.Source, staging)
		})
		if err != nil {
			ui.PrintError(err.Error())
			ui.Blank()
			return
		}
		if agent.Source.Sha256 != "" {
			ui.Check("Intégrité", "sha256 identique à la version publiée")
		} else {
			ui.PrintWarning("Code non figé : téléchargé depuis la branche par défaut, sans vérification d'empreinte.")
		}
		if agent.ReviewStatus != "" && agent.ReviewStatus != "published" {
			ui.PrintWarning("Version pas encore validée par la revue de sécurité de la marketplace (" + agent.ReviewStatus + ").")
		}

		local, err := internal.LocalManifest(staging)
		if err != nil {
			ui.PrintError("Agent refusé : " + err.Error())
			ui.Blank()
			return
		}
		agent = internal.WithLocalManifest(agent, staging)
		if agent.Description == "" {
			agent.Description = local.Description
		}
		if err := internal.ValidateManifest(agent); err != nil {
			ui.PrintError("Agent refusé : " + err.Error())
			ui.Blank()
			return
		}
		if strings.TrimSpace(agent.Run) == "" {
			ui.PrintError("Agent refusé : son manifest ne déclare pas d'entrypoint (commande à lancer).")
			ui.Blank()
			return
		}

		ui.Blank()
		printPermissions(agent)
		if !installYes && !confirm("Installer cet agent avec ces permissions ?") {
			ui.Blank()
			ui.PrintWarning("Installation annulée, rien n'a été modifié.")
			ui.Blank()
			return
		}

		if err := os.RemoveAll(agentDir); err != nil {
			ui.PrintError("Impossible de remplacer l'ancienne version : " + err.Error())
			ui.Blank()
			return
		}
		if err := os.Rename(staging, agentDir); err != nil {
			ui.PrintError("Erreur d'installation : " + err.Error())
			ui.Blank()
			return
		}

		reg := internal.LoadRegistry()
		reg.Agents[agent.Name] = agent
		if err := internal.SaveRegistry(reg); err != nil {
			ui.PrintError("Erreur de sauvegarde : " + err.Error())
			ui.Blank()
			return
		}

		if len(agent.Requires) > 0 {
			keys := internal.LoadKeys()
			needsSave := false

			ui.Blank()
			fmt.Println(ui.StyleMuted.Render("  Secrets demandés par l'agent (stockés dans ~/.odin/keys.json) :"))
			ui.Blank()

			reader := bufio.NewReader(os.Stdin)
			for _, keyName := range agent.Requires {
				if _, already := keys[keyName]; already {
					fmt.Printf("  %s %s\n", ui.StyleMuted.Render(keyName+":"), ui.StyleMuted.Render("(déjà renseigné)"))
					continue
				}
				fmt.Printf("  %s ", ui.StyleAccent.Render(keyName+":"))
				value, _ := reader.ReadString('\n')
				value = strings.TrimSpace(value)
				if value != "" {
					keys[keyName] = value
					needsSave = true
				}
			}

			if needsSave {
				if err := internal.SaveKeys(keys); err != nil {
					ui.PrintError("Erreur de sauvegarde des clés : " + err.Error())
					ui.Blank()
					return
				}
			}
			ui.Blank()
		}

		// Prebuild the sandbox so the first run starts right away; `odin run`
		// builds it otherwise.
		if version, err := internal.DockerAvailable(); err != nil {
			ui.PrintWarning("Docker indisponible (" + err.Error() + ") : l'image isolée sera construite au premier run.")
		} else {
			ui.Check("Docker", "démon "+version)
			ensureImage(agent, agentDir)
		}

		ui.Blank()
		ui.PrintSuccess(fmt.Sprintf("%s@%s installé", agent.Name, agent.Version))
		if agent.LLM && internal.LoadConfig().LLM == nil {
			ui.Blank()
			fmt.Println(ui.StyleMuted.Render("  Cet agent utilise un LLM. Configurez-en un avant de le lancer :"))
			fmt.Println("  " + ui.StyleAccent.Render("odin config llm"))
		}
		ui.Blank()
	},
}

// printPermissions shows what the agent will be allowed to do in its
// sandbox, before the user agrees to install it.
func printPermissions(agent internal.Agent) {
	var granted []string
	for _, perm := range internal.KnownPermissions(agent) {
		granted = append(granted, "✓ "+internal.PermissionLabels[perm])
	}
	if agent.LLM {
		granted = append(granted, "✓ Utiliser le LLM configuré dans odin")
	}
	if len(agent.Requires) > 0 {
		granted = append(granted, "!✓ Recevoir les secrets : "+strings.Join(agent.Requires, ", "))
	}
	if len(granted) == 0 {
		granted = []string{"aucune permission : isolé de vos fichiers et du réseau"}
	}
	rows := []ui.Row{{Label: "Autorisé", Values: granted}}
	if p := internal.PolicyFor(agent); len(p.Unknown) > 0 {
		rows = append(rows, ui.Row{Label: "Ignoré", Values: []string{"!inconnues, non accordées : " + strings.Join(p.Unknown, ", ")}})
	}
	rows = append(rows, ui.Row{Label: "Toujours", Values: []string{
		"exécuté dans un conteneur isolé, détruit après chaque run",
		"aucun accès au reste de votre machine ni à vos autres secrets",
	}})
	ui.SandboxBox("Permissions demandées par "+agent.Name, rows)
}

// confirm asks a yes/no question; anything but an explicit no accepts.
// Without a terminal it refuses: use --yes.
func confirm(question string) bool {
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		ui.Blank()
		ui.PrintError("Confirmation impossible sans terminal : relancez avec --yes.")
		return false
	}
	fmt.Printf("\n  %s %s ", ui.StyleHeader.Render(question), ui.StyleMuted.Render("[O/n]"))
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "n", "non", "no":
		return false
	}
	return true
}

// reinstallState compares the installed agent with the one about to be
// installed. upToDate means the same published code is already in place;
// note describes what the install will replace, if anything.
func reinstallState(prev internal.Agent, installed bool, next internal.Agent, dirOK bool) (upToDate bool, note string) {
	if !installed {
		return false, ""
	}
	if !dirOK {
		return false, "Installation précédente incomplète : elle est remplacée."
	}
	if prev.Source == nil {
		// Installed by an older odin (whole repository cloned).
		return false, "Installation précédente au format d'une ancienne version d'odin : elle est remplacée."
	}
	pinned := next.Source != nil && next.Source.Sha256 != ""
	if pinned && prev.Source.Sha256 == next.Source.Sha256 && prev.Source.Subdir == next.Source.Subdir {
		return true, ""
	}
	if prev.Version != "" && next.Version != "" && prev.Version != next.Version {
		return false, fmt.Sprintf("Mise à jour de %s : %s → %s", next.Name, prev.Version, next.Version)
	}
	return false, "Remplace la version de " + next.Name + " déjà installée."
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// parseNameVersion splits "name@version" into (name, version).
// If no version is specified, returns "latest".
func parseNameVersion(input string) (string, string) {
	parts := strings.SplitN(input, "@", 2)
	if len(parts) == 2 && parts[1] != "" {
		return parts[0], parts[1]
	}
	return parts[0], "latest"
}

func init() {
	installCmd.Flags().StringVar(&installRepo, "repo", "", "GitHub owner/repo[/sous-dossier] à utiliser directement (bypass registry)")
	installCmd.Flags().BoolVarP(&installYes, "yes", "y", false, "accepte les permissions de l'agent sans confirmation")
	installCmd.Flags().BoolVar(&installForce, "force", false, "réinstalle l'agent même s'il est déjà installé et à jour")
	rootCmd.AddCommand(installCmd)
}
