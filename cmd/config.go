package cmd

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/ESP-ODIN/cli/internal"
	"github.com/ESP-ODIN/cli/ui"
	"github.com/spf13/cobra"
)

var (
	configProvider  string
	configModel     string
	configOllamaURL string
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Configure le CLI (LLM utilisé par les agents…)",
}

var configLLMCmd = &cobra.Command{
	Use:   "llm",
	Short: "Choisit le LLM injecté dans les agents (Ollama local ou OpenRouter)",
	Long: "Choisit le LLM fourni aux agents qui déclarent `llm = true`.\n" +
		"Sans option, la configuration est interactive.\n\n" +
		"Le fournisseur choisi est essayé en premier ; l'autre sert de secours\n" +
		"s'il est utilisable (Ollama démarré avec le modèle, ou clé OpenRouter).",
	Example: "  odin config llm\n" +
		"  odin config llm --provider ollama --model qwen3:8b\n" +
		"  odin config llm --provider openrouter --model openrouter/auto",
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		if err := configureLLM(); err != nil {
			ui.Blank()
			ui.PrintError(err.Error())
			ui.Blank()
			os.Exit(1)
		}
	},
}

func configureLLM() error {
	cfg := internal.LoadConfig()
	llm := cfg.LLM
	if llm == nil {
		llm = &internal.LLMConfig{}
	}

	if configProvider != "" {
		if err := applyLLMFlags(llm); err != nil {
			return err
		}
	} else if err := promptLLMConfig(llm); err != nil {
		return err
	}

	cfg.LLM = llm
	if err := internal.SaveConfig(cfg); err != nil {
		return fmt.Errorf("sauvegarde de la configuration : %w", err)
	}
	ui.PrintSuccess("Configuration LLM enregistrée (" + internal.ConfigPath() + ")")
	ui.Blank()
	return nil
}

var configBudgetCmd = &cobra.Command{
	Use:   "budget",
	Short: "Plafonne ce que chaque run peut consommer en LLM",
	Long: "Plafonne les tokens et le coût LLM de chaque `odin run`. Au plafond, odin\n" +
		"refuse les appels suivants de l'agent. 0 retire un plafond.\n" +
		"Sans option, la configuration est interactive.\n" +
		"Le coût vient d'OpenRouter ; avec Ollama, seul le plafond de tokens compte.",
	Example: "  odin config budget\n" +
		"  odin config budget --max-tokens 50000\n" +
		"  odin config budget --max-cost 0.50\n" +
		"  odin config budget --max-tokens 0",
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		if err := configureBudget(cmd); err != nil {
			ui.Blank()
			ui.PrintError(err.Error())
			ui.Blank()
			os.Exit(1)
		}
	},
}

func configureBudget(cmd *cobra.Command) error {
	cfg := internal.LoadConfig()
	if cfg.LLM == nil {
		cfg.LLM = &internal.LLMConfig{}
	}
	tokens, cost := cmd.Flags().Changed("max-tokens"), cmd.Flags().Changed("max-cost")
	if tokens {
		cfg.LLM.MaxTokens, _ = cmd.Flags().GetInt("max-tokens") // type garanti par init
	}
	if cost {
		cfg.LLM.MaxCost, _ = cmd.Flags().GetFloat64("max-cost") // type garanti par init
	}
	if !tokens && !cost {
		if err := promptBudget(bufio.NewReader(os.Stdin), cfg.LLM); err != nil {
			return err
		}
	}
	if err := cfg.LLM.Budget().Validate(); err != nil {
		return err
	}
	if err := internal.SaveConfig(cfg); err != nil {
		return fmt.Errorf("sauvegarde de la configuration : %w", err)
	}
	summary := "aucun plafond"
	if cfg.LLM.Budget().Limited() {
		summary = budgetSummary(cfg.LLM.Budget(), cfg.LLM.Provider)
	}
	ui.PrintSuccess("Budget LLM enregistré : " + summary)
	ui.Blank()
	return nil
}

// promptBudget lets the user pick which limit to change, then its value.
func promptBudget(in *bufio.Reader, llm *internal.LLMConfig) error {
	tokens, cost := "sans plafond", "sans plafond"
	if llm.MaxTokens > 0 {
		tokens = internal.FormatCount(llm.MaxTokens)
	}
	if llm.MaxCost > 0 {
		cost = internal.FormatCost(llm.MaxCost)
	}

	ui.Blank()
	fmt.Println("  " + ui.StyleHeader.Render("Budget LLM de chaque run"))
	ui.Blank()
	fmt.Println("  1) " + ui.StyleAccent.Render("Tokens") + ui.StyleMuted.Render("   actuel : "+tokens))
	fmt.Println("  2) " + ui.StyleAccent.Render("Coût") + ui.StyleMuted.Render("     actuel : "+cost+" · OpenRouter seulement, Ollama est gratuit"))
	fmt.Println("  3) " + ui.StyleAccent.Render("Retirer tous les plafonds"))
	ui.Blank()

	def := "1"
	if llm.Provider == internal.ProviderOpenRouter {
		def = "2"
	}
	switch ask(in, "Choix", def) {
	case "1":
		answer := ask(in, "Tokens max par run (0 = sans plafond)", fmt.Sprint(llm.MaxTokens))
		v, err := strconv.Atoi(removeSpaces(answer))
		if err != nil {
			return fmt.Errorf("nombre de tokens invalide : %q (exemple : 50000)", answer)
		}
		llm.MaxTokens = v
	case "2":
		answer := ask(in, "Coût max par run en dollars (0 = sans plafond)", strconv.FormatFloat(llm.MaxCost, 'f', -1, 64))
		v, err := strconv.ParseFloat(strings.Replace(removeSpaces(answer), ",", ".", 1), 64)
		if err != nil || math.IsInf(v, 0) {
			return fmt.Errorf("coût invalide : %q (exemple : 0,50)", answer)
		}
		llm.MaxCost = v
	case "3":
		llm.MaxTokens, llm.MaxCost = 0, 0
	default:
		return fmt.Errorf("choix invalide (1, 2 ou 3)")
	}
	ui.Blank()
	return nil
}

// removeSpaces accepts numbers typed as "50 000".
func removeSpaces(s string) string { return strings.Join(strings.Fields(s), "") }

var configShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Affiche la configuration actuelle",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		llm := internal.LoadConfig().LLM
		ui.Blank()
		if llm == nil || llm.Provider == "" {
			fmt.Println(ui.StyleMuted.Render("  Aucun LLM configuré. Lancez : odin config llm"))
			ui.Blank()
			return
		}
		row := func(k, v string) {
			fmt.Printf("  %s %s\n", ui.StyleMuted.Render(fmt.Sprintf("%-20s", k)), v)
		}
		row("Fournisseur", ui.StyleAccent.Render(llm.Provider))
		row("Ollama URL", llm.OllamaURL())
		row("Ollama modèle", llm.OllamaModel())
		row("OpenRouter modèle", llm.OpenRouterModel())
		if hasOpenRouterKey(internal.LoadKeys()) {
			row("OpenRouter clé", "enregistrée")
		} else {
			row("OpenRouter clé", ui.StyleMuted.Render("absente"))
		}
		row("Budget", budgetSummary(llm.Budget(), llm.Provider))

		ui.Blank()
		env, warn, err := internal.ResolveLLM(llm, internal.LoadKeys())
		if err != nil {
			printLLMError(err)
			return
		}
		if warn != "" {
			ui.PrintWarning(warn)
		}
		ui.PrintSuccess(fmt.Sprintf("Prêt : %s / %s", env.Provider, env.Model))
		ui.Blank()
	},
}

// applyLLMFlags configures the LLM from command-line flags (no prompts).
func applyLLMFlags(llm *internal.LLMConfig) error {
	switch configProvider {
	case internal.ProviderOllama:
		if configModel != "" {
			llm.Ollama.Model = configModel
		}
		if configOllamaURL != "" {
			llm.Ollama.URL = configOllamaURL
		}
	case internal.ProviderOpenRouter:
		if configModel != "" {
			llm.OpenRouter.Model = configModel
		}
		if !hasOpenRouterKey(internal.LoadKeys()) {
			ui.PrintWarning("Aucune clé " + internal.OpenRouterKeyName + " : lancez `odin config llm` sans option pour la saisir.")
		}
	default:
		return fmt.Errorf("fournisseur inconnu %q (attendu : %s ou %s)",
			configProvider, internal.ProviderOllama, internal.ProviderOpenRouter)
	}
	llm.Provider = configProvider
	return nil
}

// promptLLMConfig walks the user through the LLM configuration.
func promptLLMConfig(llm *internal.LLMConfig) error {
	in := bufio.NewReader(os.Stdin)
	keys := internal.LoadKeys()

	ui.Blank()
	fmt.Println("  " + ui.StyleHeader.Render("Configuration du LLM utilisé par les agents"))
	ui.Blank()
	fmt.Println("  1) " + ui.StyleAccent.Render("Local (Ollama)") + ui.StyleMuted.Render("  gratuit, sans quota, tourne sur votre machine"))
	fmt.Println("  2) " + ui.StyleAccent.Render("OpenRouter") + ui.StyleMuted.Render("      modèles cloud, nécessite une clé API"))
	ui.Blank()

	def := "1"
	if llm.Provider == internal.ProviderOpenRouter {
		def = "2"
	}
	switch ask(in, "Fournisseur", def) {
	case "1":
		llm.Provider = internal.ProviderOllama
	case "2":
		llm.Provider = internal.ProviderOpenRouter
	default:
		return fmt.Errorf("choix invalide (1 ou 2)")
	}
	ui.Blank()

	var err error
	if llm.Provider == internal.ProviderOllama {
		promptOllama(in, llm)
		ui.Blank()
		fmt.Println(ui.StyleMuted.Render("  OpenRouter peut servir de secours si Ollama est indisponible."))
		err = promptOpenRouterKey(in, keys, false)
	} else {
		if err = promptOpenRouterKey(in, keys, true); err == nil {
			llm.OpenRouter.Model = ask(in, "Modèle OpenRouter", llm.OpenRouterModel())
		}
	}
	ui.Blank()
	return err
}

func promptOllama(in *bufio.Reader, llm *internal.LLMConfig) {
	url := llm.OllamaURL()
	models, err := internal.OllamaModels(url)
	if err != nil {
		ui.PrintWarning("Ollama ne répond pas sur " + url + ".")
		fmt.Println(ui.StyleMuted.Render("    Installez-le (https://ollama.com/download) puis lancez : ollama serve"))
	} else if len(models) > 0 {
		ui.PrintSuccess("Ollama détecté sur " + url)
		fmt.Println(ui.StyleMuted.Render("    Modèles installés : " + strings.Join(models, ", ")))
	} else {
		ui.PrintSuccess("Ollama détecté sur " + url + " (aucun modèle installé)")
	}
	ui.Blank()

	llm.Ollama.Model = ask(in, "Modèle Ollama", llm.OllamaModel())
	if err == nil && !internal.HasOllamaModel(models, llm.Ollama.Model) {
		ui.PrintWarning("Modèle non téléchargé. Lancez : ollama pull " + llm.Ollama.Model)
	}
}

// promptOpenRouterKey asks for the OpenRouter key unless one is already
// saved. With required=false an empty answer skips it.
func promptOpenRouterKey(in *bufio.Reader, keys map[string]string, required bool) error {
	if hasOpenRouterKey(keys) {
		fmt.Printf("  %s %s\n", ui.StyleMuted.Render(internal.OpenRouterKeyName+":"), ui.StyleMuted.Render("(déjà enregistrée)"))
		return nil
	}
	label := internal.OpenRouterKeyName
	if !required {
		label += " (Entrée pour ignorer)"
	} else {
		fmt.Println(ui.StyleMuted.Render("  Créez une clé sur https://openrouter.ai/keys"))
	}
	key := ask(in, label, "")
	if key == "" {
		if required {
			return fmt.Errorf("une clé OpenRouter est nécessaire pour ce fournisseur")
		}
		return nil
	}
	keys[internal.OpenRouterKeyName] = key
	if err := internal.SaveKeys(keys); err != nil {
		return fmt.Errorf("sauvegarde de la clé : %w", err)
	}
	return nil
}

func hasOpenRouterKey(keys map[string]string) bool {
	return keys[internal.OpenRouterKeyName] != "" || os.Getenv(internal.OpenRouterKeyName) != ""
}

// ask prints a prompt and returns the trimmed answer, or def when empty.
func ask(in *bufio.Reader, label, def string) string {
	if def != "" {
		fmt.Printf("  %s %s ", ui.StyleAccent.Render(label), ui.StyleMuted.Render("["+def+"] :"))
	} else {
		fmt.Printf("  %s ", ui.StyleAccent.Render(label+" :"))
	}
	line, _ := in.ReadString('\n')
	if v := strings.TrimSpace(line); v != "" {
		return v
	}
	return def
}

func init() {
	configLLMCmd.Flags().StringVar(&configProvider, "provider", "", "ollama ou openrouter (désactive le mode interactif)")
	configLLMCmd.Flags().StringVar(&configModel, "model", "", "modèle à utiliser pour ce fournisseur")
	configLLMCmd.Flags().StringVar(&configOllamaURL, "ollama-url", "", "URL du serveur Ollama (défaut "+internal.DefaultOllamaURL+")")
	configBudgetCmd.Flags().Int("max-tokens", 0, "tokens LLM par run (0 = sans plafond)")
	configBudgetCmd.Flags().Float64("max-cost", 0, "coût LLM par run en dollars, via OpenRouter (0 = sans plafond)")
	configCmd.AddCommand(configLLMCmd, configBudgetCmd, configShowCmd)
	rootCmd.AddCommand(configCmd)
}
