package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/crush/internal/keybinds"
	"github.com/invopop/jsonschema"
	"github.com/spf13/cobra"
)

var (
	keybindsCategory string
	keybindsAction   string
	keybindsChanged  bool
	keybindsJSON     bool
)

var keybindsCmd = &cobra.Command{
	Use:   "keybinds",
	Short: "List keybinds with their current and default keys",
	Long: `List every keybind as category.action with the keys it is bound to now and by default.

Rebind keys under "keybinds" in crush.json: a bare action such as "accept"
rebinds it everywhere, "category.action" such as "models.accept" overrides it
in one place, and "none" unbinds.`,
	Example: `# List every keybind
crush keybinds

# Only the ones the config changed
crush keybinds --changed

# Every category an action is used in
crush keybinds --action accept`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if err := loadKeybindsConfig(cmd); err != nil {
			return err
		}
		var specs []*keybinds.Spec
		for _, s := range keybinds.All() {
			if (keybindsCategory == "" || s.Category == keybindsCategory) &&
				(keybindsAction == "" || s.Action == keybindsAction) &&
				(!keybindsChanged || s.Changed()) {
				specs = append(specs, s)
			}
		}
		if keybindsJSON {
			return writeKeybindsJSON(cmd.OutOrStdout(), specs)
		}
		return writeKeybindsTable(cmd.OutOrStdout(), specs)
	},
}

var keybindsCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Validate the keybinds config without starting Crush",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if err := loadKeybindsConfig(cmd); err != nil {
			return err
		}
		cmd.Println("Keybinds config is valid.")
		return nil
	},
}

func init() {
	keybindsCmd.Flags().StringVar(&keybindsCategory, "category", "", "only list keybinds in this category")
	keybindsCmd.Flags().StringVar(&keybindsAction, "action", "", "only list keybinds for this action")
	keybindsCmd.Flags().BoolVar(&keybindsChanged, "changed", false, "only list keybinds the config changed")
	keybindsCmd.Flags().BoolVar(&keybindsJSON, "json", false, "output in JSON format")
	keybindsCmd.AddCommand(keybindsCheckCmd)
	rootCmd.AddCommand(keybindsCmd)
}

func loadKeybindsConfig(cmd *cobra.Command) error {
	store, err := loadLocalConfig(cmd)
	if err != nil {
		return err
	}
	if err := keybinds.Load(store.Config().Keybinds); err != nil {
		return fmt.Errorf("invalid keybinds config:\n%w", err)
	}
	return nil
}

type keybindJSON struct {
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Action   string   `json:"action"`
	Keys     []string `json:"keys"`
	Defaults []string `json:"defaults"`
	Changed  bool     `json:"changed"`
}

func writeKeybindsJSON(w io.Writer, specs []*keybinds.Spec) error {
	out := make([]keybindJSON, 0, len(specs))
	for _, s := range specs {
		out = append(out, keybindJSON{
			Name:     s.Name,
			Category: s.Category,
			Action:   s.Action,
			Keys:     s.Keys(),
			Defaults: s.Defaults,
			Changed:  s.Changed(),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func writeKeybindsTable(w io.Writer, specs []*keybinds.Spec) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEYBIND\tKEYS\tDEFAULT")
	for _, s := range specs {
		def := ""
		if s.Changed() {
			def = formatKeys(s.Defaults)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", s.Name, formatKeys(s.Keys()), def)
	}
	return tw.Flush()
}

// formatKeys lists keys for the terminal, quoting the ones that are
// whitespace so space stays visible.
func formatKeys(keys []string) string {
	if len(keys) == 0 {
		return keybinds.None
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k
		if strings.TrimSpace(k) == "" {
			out[i] = fmt.Sprintf("%q", k)
		}
	}
	return strings.Join(out, ", ")
}

// setKeybindsProperties lists every keybind and action in the schema's
// keybinds property, so editors autocomplete them and flag typos.
func setKeybindsProperties(schema *jsonschema.Schema) {
	def, ok := schema.Definitions["Config"]
	if !ok || def.Properties == nil {
		return
	}
	prop, ok := def.Properties.Get("keybinds")
	if !ok {
		return
	}
	keys := keybinds.Keys{}.JSONSchema()
	categories := map[string][]string{}
	defaults := map[string][]string{}
	props := jsonschema.NewProperties()
	for _, s := range keybinds.All() {
		categories[s.Action] = append(categories[s.Action], s.Category)
		defaults[s.Action] = s.Defaults
		props.Set(s.Name, &jsonschema.Schema{
			OneOf:       keys.OneOf,
			Description: "Default: " + strings.Join(s.Defaults, ", "),
		})
	}
	for _, action := range slices.Sorted(maps.Keys(categories)) {
		props.Set(action, &jsonschema.Schema{
			OneOf: keys.OneOf,
			Description: fmt.Sprintf("Rebinds %s in %s. Default: %s",
				action, strings.Join(categories[action], ", "), strings.Join(defaults[action], ", ")),
		})
	}
	prop.Properties = props
	prop.AdditionalProperties = jsonschema.FalseSchema
}
