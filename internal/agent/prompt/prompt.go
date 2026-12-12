package prompt

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
)

// Prompt represents a template-based prompt generator.
type Prompt struct {
	name       string
	template   *template.Template
	now        func() time.Time
	platform   string
	workingDir string
	canWrite   bool
	toolNames  []string

	// needsGitStatus reports whether the template mentions GitStatus.
	// Collecting it spawns git twice, and prompts such as the task
	// subagent's are rebuilt on every turn without ever rendering it.
	needsGitStatus bool

	// skillOverrides fetches the repository-scoped skill toggle state at
	// Build time: which skills the repository disabled and which it
	// re-enabled over the config. Nil means no overrides.
	skillOverrides func(ctx context.Context) (disabled, enabled []string)
}

type PromptDat struct {
	Provider           string
	Model              string
	Config             config.Config
	WorkingDir         string
	IsGitRepo          bool
	Platform           string
	Date               string
	GitStatus          string
	ContextFiles       []ContextFile
	GlobalContextFiles []ContextFile
	AvailSkillXML      string
	CanWrite           bool
	// ToolNames are the tools the agent is actually given, which is not
	// always its whole configured set: some tools depend on the run mode.
	ToolNames []string
}

// HasTool reports whether the agent is given the named tool.
func (d PromptDat) HasTool(name string) bool {
	return slices.Contains(d.ToolNames, name)
}

// Tools returns the subset of names the agent is given, in the order asked.
func (d PromptDat) Tools(names ...string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !d.HasTool(name) })
}

type ContextFile struct {
	Path    string
	Content string
}

type Option func(*Prompt)

func WithTimeFunc(fn func() time.Time) Option {
	return func(p *Prompt) {
		p.now = fn
	}
}

func WithPlatform(platform string) Option {
	return func(p *Prompt) {
		p.platform = platform
	}
}

// WithCanWrite marks the prompt as belonging to an agent that can edit files.
func WithCanWrite(canWrite bool) Option {
	return func(p *Prompt) {
		p.canWrite = canWrite
	}
}

// WithToolNames sets the tools the agent is actually given, so a prompt that
// advertises its tools cannot promise one that was never attached.
func WithToolNames(names []string) Option {
	return func(p *Prompt) {
		p.toolNames = names
	}
}

func WithWorkingDir(workingDir string) Option {
	return func(p *Prompt) {
		p.workingDir = workingDir
	}
}

// WithSkillOverrides supplies the repository-scoped skill toggle state,
// evaluated when the prompt is built. disabled lists skills turned off
// for the repository; enabled lists config-disabled skills turned back
// on for it.
func WithSkillOverrides(disabled, enabled func(ctx context.Context) []string) Option {
	return func(p *Prompt) {
		p.skillOverrides = func(ctx context.Context) (d, e []string) {
			if disabled != nil {
				d = disabled(ctx)
			}
			if enabled != nil {
				e = enabled(ctx)
			}
			return d, e
		}
	}
}

// NewPrompt parses promptTemplate up front, so a malformed template fails
// here instead of on every turn that builds it.
func NewPrompt(name, promptTemplate string, opts ...Option) (*Prompt, error) {
	t, err := template.New(name).Funcs(template.FuncMap{"join": strings.Join}).Parse(promptTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing %s prompt template: %w", name, err)
	}
	p := &Prompt{
		name:     name,
		template: t,
		now:      time.Now,
		// A plain text match is deliberately conservative: any template
		// that could reach the field names it, so none goes without.
		needsGitStatus: strings.Contains(promptTemplate, "GitStatus"),
	}
	for _, opt := range opts {
		opt(p)
	}
	return p, nil
}

func (p *Prompt) Build(ctx context.Context, provider, model string, store *config.ConfigStore) (string, error) {
	var sb strings.Builder
	d, err := p.promptData(ctx, provider, model, store)
	if err != nil {
		return "", err
	}
	if err := p.template.Execute(&sb, d); err != nil {
		return "", fmt.Errorf("executing template: %w", err)
	}

	return sb.String(), nil
}

func processFile(filePath string) *ContextFile {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return nil
	}
	return &ContextFile{
		Path:    filePath,
		Content: string(content),
	}
}

func processContextPath(p string, store *config.ConfigStore) []ContextFile {
	var contexts []ContextFile
	fullPath := filepathext.SmartJoin(store.WorkingDir(), p)
	info, err := os.Stat(fullPath)
	if err != nil {
		return contexts
	}
	if info.IsDir() {
		filepath.WalkDir(fullPath, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				if result := processFile(path); result != nil {
					contexts = append(contexts, *result)
				}
			}
			return nil
		})
	} else {
		result := processFile(fullPath)
		if result != nil {
			contexts = append(contexts, *result)
		}
	}
	return contexts
}

// ExpandPath resolves ~ and environment variables in a config-supplied path.
func ExpandPath(path string, store *config.ConfigStore) string {
	path = home.Long(path)
	// Handle environment variable expansion using the same pattern as config
	if strings.HasPrefix(path, "$") {
		if expanded, err := store.Resolver().ResolveValue(path); err == nil {
			path = expanded
		}
	}

	return path
}

// loadContextFiles loads and deduplicates context files from a list of paths.
func loadContextFiles(paths []string, store *config.ConfigStore) map[string][]ContextFile {
	files := map[string][]ContextFile{}
	for _, pth := range paths {
		expanded := ExpandPath(pth, store)
		pathKey := strings.ToLower(expanded)
		if _, ok := files[pathKey]; ok {
			continue
		}
		files[pathKey] = processContextPath(expanded, store)
	}
	return files
}

func (p *Prompt) promptData(ctx context.Context, provider, model string, store *config.ConfigStore) (PromptDat, error) {
	workingDir := cmp.Or(p.workingDir, store.WorkingDir())
	platform := cmp.Or(p.platform, runtime.GOOS)

	cfg := store.Config()
	contextFiles := loadContextFiles(cfg.Options.ContextPaths, store)
	globalContextFiles := loadContextFiles(cfg.Options.GlobalContextPaths, store)

	// Discover and load skills metadata.
	var availSkillXML string

	// Start with builtin skills.
	allSkills := skills.DiscoverBuiltin()
	builtinNames := make(map[string]bool, len(allSkills))
	for _, s := range allSkills {
		builtinNames[s.Name] = true
	}

	// Discover user skills from configured paths.
	if len(cfg.Options.SkillsPaths) > 0 {
		expandedPaths := make([]string, 0, len(cfg.Options.SkillsPaths))
		for _, pth := range cfg.Options.SkillsPaths {
			expandedPaths = append(expandedPaths, ExpandPath(pth, store))
		}
		for _, userSkill := range skills.Discover(expandedPaths) {
			if builtinNames[userSkill.Name] {
				slog.Warn("User skill overrides builtin skill", "name", userSkill.Name)
			}
			allSkills = append(allSkills, userSkill)
		}
	}

	// Deduplicate: user skills override builtins with the same name.
	allSkills = skills.Deduplicate(allSkills)

	// Filter out disabled skills.
	allSkills = skills.Filter(allSkills, cfg.Options.DisabledSkills)

	// Apply repository-scoped toggle overrides on top: repo-disabled
	// skills hide too, and config-disabled skills with a repository
	// enabled override come back for this repository.
	if p.skillOverrides != nil {
		repoDisabled, repoEnabled := p.skillOverrides(ctx)
		effective := make(map[string]bool, len(repoDisabled))
		for _, name := range repoDisabled {
			effective[name] = true
		}
		for _, name := range repoEnabled {
			delete(effective, name)
		}
		if len(effective) > 0 {
			disabled := make([]string, 0, len(effective))
			for name := range effective {
				disabled = append(disabled, name)
			}
			slices.Sort(disabled)
			allSkills = skills.Filter(allSkills, disabled)
		}
	}

	if len(allSkills) > 0 {
		availSkillXML = skills.ToPromptXML(allSkills)
	}

	isGit := isGitRepo(store.WorkingDir())
	data := PromptDat{
		Provider:      provider,
		Model:         model,
		Config:        *cfg,
		WorkingDir:    filepath.ToSlash(workingDir),
		IsGitRepo:     isGit,
		Platform:      platform,
		Date:          p.now().Format("1/2/2006"),
		AvailSkillXML: availSkillXML,
		CanWrite:      p.canWrite,
		ToolNames:     p.toolNames,
	}
	if isGit && p.needsGitStatus {
		var err error
		data.GitStatus, err = getGitStatus(ctx, store.WorkingDir())
		if err != nil {
			return PromptDat{}, err
		}
	}

	for _, files := range contextFiles {
		data.ContextFiles = append(data.ContextFiles, files...)
	}
	for _, files := range globalContextFiles {
		data.GlobalContextFiles = append(data.GlobalContextFiles, files...)
	}
	return data, nil
}

func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func getGitStatus(ctx context.Context, dir string) (string, error) {
	branch := getGitBranch(dir)
	// Nobody approved these commands, so git runs hardened, and not at all
	// unless the repository's config is known to be inert.
	if _, untrusted := shell.UntrustedGitConfig(ctx, dir); untrusted {
		return branch, nil
	}
	sh := shell.NewShell(&shell.Options{
		WorkingDir: dir,
		HardenGit:  true,
	})
	status, err := getGitStatusSummary(ctx, sh)
	if err != nil {
		return "", err
	}
	commits, err := getGitRecentCommits(ctx, sh)
	if err != nil {
		return "", err
	}
	return branch + status + commits, nil
}

// getGitBranch reads the checked-out branch straight from the repository.
// This runs on every prompt build, so it stays off the shell: spawning git
// each turn is wasted work, and a detail of prompt assembly has no business
// passing through command blocking and permission policy.
func getGitBranch(dir string) string {
	branch := gitutil.CurrentBranch(dir)
	if branch == "" {
		return ""
	}
	return fmt.Sprintf("Current branch: %s\n", branch)
}

// gitStatusMaxPaths bounds the status block: a long list of changed paths
// does not help the model plan, and the prompt is rebuilt on every turn.
const gitStatusMaxPaths = 20

func getGitStatusSummary(ctx context.Context, sh *shell.Shell) (string, error) {
	// Run git directly rather than piping through head. In a pipeline the
	// shell reports head's exit status, so a git that could not run at all
	// (no binary on PATH, a repository git refuses to read) answers with
	// nothing, which is indistinguishable from a clean tree. head is also an
	// external command: on a host without coreutils on PATH the pipeline
	// failed outright and the block was dropped.
	out, errOut, err := sh.Exec(ctx, "git status --short")
	if err != nil {
		slog.Debug("Could not read git status", "error", err, "stderr", strings.TrimSpace(errOut))
		return "Status: unavailable (git status failed)\n", nil
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "Status: clean\n", nil
	}
	if lines := strings.Split(out, "\n"); len(lines) > gitStatusMaxPaths {
		out = strings.Join(lines[:gitStatusMaxPaths], "\n") +
			fmt.Sprintf("\n(+%d more)", len(lines)-gitStatusMaxPaths)
	}
	return fmt.Sprintf("Status:\n%s\n", out), nil
}

func getGitRecentCommits(ctx context.Context, sh *shell.Shell) (string, error) {
	out, _, err := sh.Exec(ctx, "git log --oneline -n 3 2>/dev/null")
	if err != nil || out == "" {
		return "", nil
	}
	out = strings.TrimSpace(out)
	return fmt.Sprintf("Recent commits:\n%s\n", out), nil
}

func (p *Prompt) Name() string {
	return p.name
}
