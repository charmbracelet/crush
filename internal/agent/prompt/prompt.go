package prompt

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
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

	// agentInstructions is the raw body of a custom agent's Markdown file.
	// It is injected as template data, never parsed as a template.
	agentInstructions string

	// skillOverrides fetches the repository-scoped skill toggle state at
	// Build time: which skills the repository disabled and which it
	// re-enabled over the config. Nil means no overrides.
	skillOverrides func(ctx context.Context) (disabled, enabled []string)

	// skills, when non-nil, is the already-discovered skill set (builtin
	// plus user, deduplicated but not filtered), so Build does not walk the
	// filesystem again.
	skills []*skills.Skill

	// The booleans below are set from the template text at construction, so
	// a prompt that never renders a field skips the work that produces it.
	needsContextFiles bool
	needsSkills       bool
	needsGitStatus    bool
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
	// AgentInstructions is the literal body of a custom agent's Markdown
	// file. It is rendered as data and is never template-parsed.
	AgentInstructions string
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

// WithSkills supplies pre-discovered skills (builtin plus user,
// deduplicated but not filtered) so Build does not re-scan the filesystem.
// The prompt still applies the config and repository toggle filters on top.
func WithSkills(all []*skills.Skill) Option {
	return func(p *Prompt) {
		p.skills = all
	}
}

// WithAgentInstructions appends the literal instructions body to the prompt
// inside an <agent_instructions> block. The body is rendered as template data,
// so any template syntax it contains is preserved verbatim.
func WithAgentInstructions(body string) Option {
	return func(p *Prompt) {
		p.agentInstructions = body
	}
}

// NewPrompt parses promptTemplate up front, so a malformed template fails
// here instead of on every turn that builds it.
func NewPrompt(name, promptTemplate string, opts ...Option) (*Prompt, error) {
	p := &Prompt{
		name: name,
		now:  time.Now,
	}
	for _, opt := range opts {
		opt(p)
	}
	if p.agentInstructions != "" {
		promptTemplate += "\n\n<agent_instructions>\n{{.AgentInstructions}}\n</agent_instructions>\n"
	}
	t, err := template.New(name).Parse(promptTemplate)
	if err != nil {
		return nil, fmt.Errorf("parsing %s prompt template: %w", name, err)
	}
	p.template = t
	// Only pay for context files, skill discovery, and git commands when the
	// template actually renders them. The task and plan prompts do not, so
	// this keeps per-dispatch subagent builds cheap.
	p.needsContextFiles = strings.Contains(promptTemplate, ".ContextFiles") ||
		strings.Contains(promptTemplate, ".GlobalContextFiles")
	p.needsSkills = strings.Contains(promptTemplate, ".AvailSkillXML")
	p.needsGitStatus = strings.Contains(promptTemplate, ".GitStatus")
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

func processContextPath(p, workingDir string) []ContextFile {
	var contexts []ContextFile
	fullPath := filepathext.SmartJoin(workingDir, p)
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
func loadContextFiles(paths []string, store *config.ConfigStore, workingDir string) map[string][]ContextFile {
	files := map[string][]ContextFile{}
	for _, pth := range paths {
		expanded := ExpandPath(pth, store)
		pathKey := strings.ToLower(expanded)
		if _, ok := files[pathKey]; ok {
			continue
		}
		files[pathKey] = processContextPath(expanded, workingDir)
	}
	return files
}

func (p *Prompt) promptData(ctx context.Context, provider, model string, store *config.ConfigStore) (PromptDat, error) {
	workingDir := cmp.Or(p.workingDir, store.WorkingDir())
	platform := cmp.Or(p.platform, runtime.GOOS)

	cfg := store.Config()

	var contextFiles, globalContextFiles map[string][]ContextFile
	if p.needsContextFiles {
		contextFiles = loadContextFiles(cfg.Options.ContextPaths, store, workingDir)
		globalContextFiles = loadContextFiles(cfg.Options.GlobalContextPaths, store, workingDir)
	}

	var availSkillXML string
	if p.needsSkills {
		if all := p.availableSkills(ctx, cfg, store); len(all) > 0 {
			availSkillXML = skills.ToPromptXML(all)
		}
	}

	isGit := isGitRepo(workingDir)
	data := PromptDat{
		Provider:          provider,
		Model:             model,
		Config:            *cfg,
		WorkingDir:        filepath.ToSlash(workingDir),
		IsGitRepo:         isGit,
		Platform:          platform,
		Date:              p.now().Format("1/2/2006"),
		AvailSkillXML:     availSkillXML,
		CanWrite:          p.canWrite,
		ToolNames:         p.toolNames,
		AgentInstructions: p.agentInstructions,
	}
	if isGit && p.needsGitStatus {
		var err error
		data.GitStatus, err = getGitStatus(ctx, workingDir)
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

// availableSkills returns the skills the prompt may advertise. It reuses the
// caller's discovery snapshot when one was supplied, otherwise it scans the
// filesystem. Either way the config's disabled list and the
// repository-scoped toggles are applied on top.
func (p *Prompt) availableSkills(ctx context.Context, cfg *config.Config, store *config.ConfigStore) []*skills.Skill {
	allSkills := p.skills
	if allSkills == nil {
		// Start with builtin skills.
		allSkills = skills.DiscoverBuiltin()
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
	}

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

	return allSkills
}

func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func getGitStatus(ctx context.Context, dir string) (string, error) {
	branch := getGitBranch(dir)

	var (
		status, commits       string
		statusErr, commitsErr error
		wg                    sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		status, statusErr = getGitStatusSummary(ctx, dir)
	}()
	go func() {
		defer wg.Done()
		commits, commitsErr = getGitRecentCommits(ctx, dir)
	}()
	wg.Wait()

	if statusErr != nil {
		return "", statusErr
	}
	if commitsErr != nil {
		return "", commitsErr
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

func getGitStatusSummary(ctx context.Context, dir string) (string, error) {
	out, err := gitOutput(ctx, dir, "status", "--short")
	if err != nil {
		return "", nil
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "Status: clean\n", nil
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 20 {
		lines = lines[:20]
	}
	return fmt.Sprintf("Status:\n%s\n", strings.Join(lines, "\n")), nil
}

func getGitRecentCommits(ctx context.Context, dir string) (string, error) {
	out, err := gitOutput(ctx, dir, "log", "--oneline", "-n", "3")
	if err != nil || out == "" {
		return "", nil
	}
	out = strings.TrimSpace(out)
	return fmt.Sprintf("Recent commits:\n%s\n", out), nil
}

// gitOutput runs git directly. The prompt only needs its stdout; errors and
// stderr are swallowed by the callers, same as the old shell pipeline's
// "2>/dev/null".
func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (p *Prompt) Name() string {
	return p.name
}
