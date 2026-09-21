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
	"sync"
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
	features   func() []string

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
	// Compact asks for the short form of the prompt, the default: the core
	// rules without the extended guidance.
	Compact bool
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

// WithFeatures supplies the optional integrations that are actually
// live, which decides whether a skill gated behind `requires:` is shown.
//
// This is a function rather than a slice because the answer can change
// within a session: connecting memory from the command palette is meant
// to work without a restart. A slice captured when the prompt was
// constructed would freeze the answer given at startup, so the option is
// re-asked on every build instead.
//
// Leaving it unset reports no features, which hides every gated skill.
// That is the right default for the callers that do not set it — one-off
// prompts like initialize and agentic_fetch, which have no memory
// backend attached and so could not honor such a skill anyway.
func WithFeatures(fn func() []string) Option {
	return func(p *Prompt) {
		p.features = fn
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

// Build renders the prompt. omitTools names tools the agent is built
// without for this model, so the prompt does not advertise them.
func (p *Prompt) Build(ctx context.Context, provider, model string, store *config.ConfigStore, omitTools ...string) (string, error) {
	var sb strings.Builder
	d, err := p.promptData(ctx, provider, model, store, omitTools)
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

// loadContextFiles loads context files from a list of paths, including each
// file once even if several paths lead to it, such as a symlink or another
// spelling on a case-insensitive file system. The result follows the
// configured order, since any reordering changes the system prompt and busts
// the provider's prompt cache.
func loadContextFiles(paths []string, store *config.ConfigStore) []ContextFile {
	var seen []os.FileInfo
	var out []ContextFile
	for _, pth := range paths {
		for _, file := range processContextPath(ExpandPath(pth, store), store) {
			info, err := os.Stat(file.Path)
			if err != nil {
				continue
			}
			sameFile := func(other os.FileInfo) bool { return os.SameFile(info, other) }
			if !slices.ContainsFunc(seen, sameFile) {
				seen = append(seen, info)
				out = append(out, file)
			}
		}
	}
	return out
}

func (p *Prompt) promptData(ctx context.Context, provider, model string, store *config.ConfigStore, omitTools []string) (PromptDat, error) {
	workingDir := cmp.Or(p.workingDir, store.WorkingDir())
	platform := cmp.Or(p.platform, runtime.GOOS)

	cfg := store.Config()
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

	// Hide skills whose required integration is switched off. A skill
	// that documents tools the model cannot call is pure system-prompt
	// overhead on every turn, and worse, it promises the model a tool
	// that is not on its tool list.
	//
	// The features come from the live integration rather than from
	// config, because the two can disagree: an integration the user
	// enabled can still fail to start, and config alone would advertise
	// the skill anyway.
	var features []string
	if p.features != nil {
		features = p.features()
	}
	allSkills = skills.FilterUnavailable(allSkills, features)

	// Filter out disabled skills. Repository-scoped overrides merge into
	// the config list: repo-disabled skills hide even without a config
	// entry, and a repo-enabled override restores a config-disabled
	// skill unless the repository also disables it.
	disabled := cfg.Options.DisabledSkills
	if p.skillOverrides != nil {
		repoDisabled, repoEnabled := p.skillOverrides(ctx)
		disabled = skills.EffectiveDisabled(disabled, repoDisabled, repoEnabled)
	}
	allSkills = skills.Filter(allSkills, disabled)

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
		Compact:       cfg.Options.UseCompactPrompt(),
		ToolNames: slices.DeleteFunc(slices.Clone(p.toolNames), func(name string) bool {
			return slices.Contains(omitTools, name)
		}),

		ContextFiles:       loadContextFiles(cfg.Options.ContextPaths, store),
		GlobalContextFiles: loadContextFiles(cfg.Options.GlobalContextPaths, store),
	}
	if isGit && p.needsGitStatus {
		var err error
		data.GitStatus, err = getGitStatus(ctx, store.WorkingDir())
		if err != nil {
			return PromptDat{}, err
		}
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
	// The first request waits on this, so both commands run at once and
	// straight from os/exec: the shell interpreter costs more than git.
	var status string
	var wg sync.WaitGroup
	wg.Go(func() { status = getGitStatusSummary(ctx, dir) })
	commits := getGitRecentCommits(ctx, dir)
	wg.Wait()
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

// gitStatusLines caps how many lines of `git status --short` the prompt
// shows.
const gitStatusLines = 20

func getGitStatusSummary(ctx context.Context, dir string) string {
	out, err := shell.HardenedGit(ctx, dir, "status", "--short")
	if err != nil {
		return ""
	}
	if lines := strings.SplitAfterN(out, "\n", gitStatusLines+1); len(lines) > gitStatusLines {
		out = strings.Join(lines[:gitStatusLines], "")
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "Status: clean\n"
	}
	return fmt.Sprintf("Status:\n%s\n", out)
}

func getGitRecentCommits(ctx context.Context, dir string) string {
	out, err := shell.HardenedGit(ctx, dir, "log", "--oneline", "-n", "3")
	if err != nil || out == "" {
		return ""
	}
	out = strings.TrimSpace(out)
	return fmt.Sprintf("Recent commits:\n%s\n", out)
}

func (p *Prompt) Name() string {
	return p.name
}
