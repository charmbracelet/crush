package dialog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/workspace"
)

// LocalSetupID identifies the local server setup dialog.
const LocalSetupID = "local-setup"

var errInvalidServerAddress = errors.New("invalid server address")

type localStep int

const (
	localAddress localStep = iota
	localProbing
	localFailed
	localChoosing
	localReady
	localSaving
	localServerMode
	localConfigured
)

// LocalSetup connects to one server and offers only the models it serves.
type LocalSetup struct {
	authBase
	provider       catwalk.Provider
	step, previous localStep
	address        string
	input          textinput.Model
	problem        string
	hint           string
	models         *list.List
	listArea       image.Rectangle
	lastClick      time.Time
	cancel         context.CancelFunc
}

// NewLocalSetup probes a preset loopback address only after the user picks
// its provider. LiteLLM can be a remote proxy, so ask for its address first.
func NewLocalSetup(com *common.Common, provider catwalk.Provider) (*LocalSetup, tea.Cmd) {
	m := &LocalSetup{
		authBase: newAuthBase(com, com.Styles.Dialog.Spinner),
		provider: provider,
		input:    textinput.New(),
		models:   list.NewList(),
	}
	m.models.RegisterRenderCallback(list.FocusedRenderCallback(m.models))
	m.models.Focus()
	m.input.SetVirtualCursor(false)
	m.input.SetStyles(com.Styles.TextInput)
	m.input.Prompt = "> "
	defer m.trackStep()

	// Even a client on the same machine cannot write provider endpoints
	// through the server API.
	if _, client := com.Workspace.(*workspace.ClientWorkspace); client || !com.Workspace.HasLocalFiles() {
		m.step = localServerMode
		return m, nil
	}
	if provider.APIEndpoint != "" {
		address, ok := localEndpoint(provider.APIEndpoint)
		if !ok {
			// Never display a template or a URL containing credentials.
			m.step = localConfigured
			return m, nil
		}
		m.address, m.input.Placeholder = address, address
		return m, m.probe()
	}
	switch provider.ID {
	case "ollama":
		m.address = "http://localhost:11434/v1"
	case "llamacpp":
		m.address = "http://localhost:8080/v1"
	case "lmstudio":
		m.address = "http://localhost:1234/v1"
	case "omlx":
		m.address = "http://localhost:8000/v1"
	default:
		m.input.Placeholder = "http://localhost:4000/v1"
		return m, m.input.Focus()
	}
	m.input.Placeholder = m.address
	return m, m.probe()
}

// ID implements Dialog.
func (m *LocalSetup) ID() string { return LocalSetupID }

func (m *LocalSetup) trackStep() {
	step := [...]string{
		localAddress:    "server address",
		localProbing:    "model discovery",
		localFailed:     "server error",
		localChoosing:   "model selection",
		localReady:      "model confirmation",
		localSaving:     "saving",
		localServerMode: "server configuration",
		localConfigured: "configured endpoint",
	}
	m.com.Onboarding.Method("local", "none", step[m.step])
}

// Local addresses are saved as config values. Keep them literal even when
// they pass through config's shell resolver on subsequent launches.
func localEndpoint(value string) (string, bool) {
	value = strings.TrimSpace(value)
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil || strings.ContainsAny(value, "$`\\'\"?# ") {
		return "", false
	}
	return strings.TrimRight(u.String(), "/"), true
}

type localModelsMsg struct {
	from   *LocalSetup
	models []catwalk.Model
	err    error
}

func (m *LocalSetup) probe() tea.Cmd {
	m.step = localProbing
	m.problem = ""
	cfg := discover.Config{ID: string(m.provider.ID), BaseURL: m.address}
	ctx, cancel := context.WithTimeout(discover.WithSameOriginRedirects(context.Background()), 3*time.Second)
	m.cancel = cancel
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		defer cancel()
		resolver := config.IdentityResolver()
		models, err := discover.DiscoverModels(ctx, cfg, resolver)
		if enrich := discover.GetEnricher(cfg.ID); err == nil && len(models) > 0 && enrich != nil {
			models, err = enrich.EnrichModels(ctx, cfg, resolver, models)
		}
		return localModelsMsg{from: m, models: models, err: err}
	})
}

func (m *LocalSetup) showModels(msg localModelsMsg) {
	m.step = localFailed
	if msg.err != nil {
		m.problem, m.hint = m.probeError(msg.err)
		return
	}
	var items []list.Item
	var models []catwalk.Model
	seen := make(map[string]bool)
	for _, model := range msg.models {
		if strings.TrimSpace(model.ID) == "" || strings.IndexFunc(model.ID, unicode.IsControl) >= 0 || seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		model.Name = model.ID
		models = append(models, model)
		items = append(items, NewModelItem(m.com.Styles, m.provider, model, ModelTypeLarge, false))
	}
	m.provider.Models = models
	m.models.SetItems(items...)
	m.models.SelectFirst()
	m.models.ScrollToTop()
	switch len(items) {
	case 0:
		m.com.Onboarding.Failed("model discovery", "no models", true)
		m.problem = "No chat models found on " + m.provider.Name + "."
		m.hint = "Load a model that supports tools, then try again."
	case 1:
		m.step = localReady
	default:
		m.step = localChoosing
	}
}

func (m *LocalSetup) probeError(err error) (string, string) {
	name := m.provider.Name
	response, ok := errors.AsType[*discover.ModelListError](err)
	if !ok {
		reason := "network"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "timeout"
		}
		m.com.Onboarding.Failed("model discovery", reason, true)
		return "Couldn’t reach " + name + ".", "Start the server or edit the address, then try again."
	}
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		m.com.Onboarding.Failed("model discovery", "authentication required", true)
		return name + " requires authentication.",
			"In crushrc, use provider add " + string(m.provider.ID) + " with --base-url and --api-key, then restart Crush."
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		m.com.Onboarding.Failed("model discovery", "service unavailable", true)
		return fmt.Sprintf("%s returned HTTP %d.", name, response.StatusCode), "Check the server, then try again."
	default:
		m.com.Onboarding.Failed("model discovery", "incompatible endpoint", true)
		return "Couldn’t list models on " + name + ".",
			"Check the API address or use provider add and model add in crushrc, then restart Crush."
	}
}

type localSavedMsg struct {
	from    *LocalSetup
	action  ActionSelectModel
	problem string
}

func (m *LocalSetup) save() tea.Cmd {
	m.step = localSaving
	ws, address, provider := m.com.Workspace, m.address, m.provider
	selected := m.models.SelectedItem().(*ModelItem).SelectedModel()
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		id := selected.Provider
		// A provider may have been configured while the dialog was open.
		// Never redirect an existing credential to the new address.
		if cfg := ws.Config(); cfg != nil && cfg.Providers != nil {
			endpoint, disabled := cfg.ProviderSetup(id)
			if disabled || endpoint != "" && strings.TrimRight(endpoint, "/") != address {
				return localSavedMsg{from: m, problem: "Update the configured server address in crushrc."}
			}
			if pc, ok := cfg.Providers.Get(id); ok && strings.TrimRight(pc.BaseURL, "/") != address {
				return localSavedMsg{from: m, problem: "The server address changed during setup."}
			}
		}
		// Replace even a cached empty result from an earlier offline start.
		local, inProcess := ws.(*workspace.AppWorkspace)
		if inProcess {
			local.Store().CacheDiscoveredModels(id, cmp.Or(provider.APIEndpoint, address), provider.Models)
		}
		var err error
		if inProcess && provider.APIEndpoint != "" {
			err = local.Store().ReloadFromDisk(context.Background())
		} else {
			err = ws.SetConfigFields(config.ScopeGlobal, map[string]any{
				config.ProviderPath(id, "type"):     id,
				config.ProviderPath(id, "name"):     provider.Name,
				config.ProviderPath(id, "base_url"): address,
			})
		}
		if err != nil {
			return localSavedMsg{from: m, problem: "Couldn’t save the server configuration."}
		}
		// A successful disk write can still leave the previous config live.
		cfg := ws.Config()
		if cfg == nil || cfg.Providers == nil || !cfg.IsModelAvailable(id, selected.Model) {
			return localSavedMsg{from: m, problem: "Couldn’t load the selected model."}
		}
		pc, _ := cfg.Providers.Get(id)
		if strings.TrimRight(pc.BaseURL, "/") != address {
			return localSavedMsg{from: m, problem: "Another configuration sets the server address."}
		}
		return localSavedMsg{from: m, action: ActionSelectModel{
			Provider: provider, Model: selected, ModelType: config.SelectedModelTypeLarge,
		}}
	})
}

// HandleMsg implements Dialog.
func (m *LocalSetup) HandleMsg(msg tea.Msg) Action {
	previous := m.step
	defer func() {
		if m.step != previous {
			m.trackStep()
		}
	}()
	switch msg := msg.(type) {
	case localModelsMsg:
		if msg.from == m && m.step == localProbing {
			m.showModels(msg)
		}
	case localSavedMsg:
		if msg.from == m && m.step == localSaving {
			if msg.problem == "" {
				return msg.action
			}
			m.com.Onboarding.Failed("server configuration", "save", true)
			m.step, m.problem = localFailed, msg.problem
			m.hint = "Check your Crush configuration, then try again."
		}
	case spinner.TickMsg:
		if m.step == localProbing || m.step == localSaving {
			return m.tickSpinner(msg)
		}
	case tea.KeyPressMsg:
		if m.step == localSaving {
			return nil
		}
		if key.Matches(msg, backKey) {
			if m.step == localAddress && m.previous != localAddress {
				m.com.Onboarding.Back()
				m.step = m.previous
				return nil
			}
			if m.cancel != nil {
				m.cancel()
			}
			return ActionClose{}
		}
		if m.step == localAddress {
			if msg.String() != "enter" {
				return m.edit(msg)
			}
			address, ok := localEndpoint(cmp.Or(m.input.Value(), m.input.Placeholder))
			if !ok {
				m.com.Onboarding.InlineError("server address", "invalid endpoint")
				m.input.Err = errInvalidServerAddress
				return nil
			}
			m.address = address
			return ActionCmd{m.probe()}
		}
		switch msg.String() {
		case "e":
			if m.provider.APIEndpoint != "" {
				return nil
			}
			if m.step == localFailed || m.step == localChoosing || m.step == localReady {
				m.previous, m.step = m.step, localAddress
				m.input.SetValue(m.address)
				m.input.CursorEnd()
				return ActionCmd{m.input.Focus()}
			}
		case "enter", "ctrl+y":
			switch m.step {
			case localFailed:
				return ActionCmd{m.probe()}
			case localChoosing:
				m.step = localReady
			case localReady:
				return ActionCmd{m.save()}
			}
		case "up", "k", "ctrl+p":
			if m.step == localChoosing {
				if !m.models.SelectPrev() {
					m.models.SelectLast()
				}
				m.models.ScrollToSelected()
			}
		case "down", "j", "ctrl+n":
			if m.step == localChoosing {
				if !m.models.SelectNext() {
					m.models.SelectFirst()
				}
				m.models.ScrollToSelected()
			}
		}
	case tea.PasteMsg:
		if m.step == localAddress {
			return m.edit(msg)
		}
	case common.CoalescedWheelMsg:
		if m.step == localChoosing && image.Pt(msg.Mouse.X, msg.Mouse.Y).In(m.listArea) {
			m.models.ScrollBy(int(msg.DeltaY))
		}
	case tea.MouseClickMsg:
		if m.step == localChoosing && msg.Button == tea.MouseLeft && image.Pt(msg.X, msg.Y).In(m.listArea) {
			i, _ := m.models.ItemIndexAtPosition(msg.X-m.listArea.Min.X, msg.Y-m.listArea.Min.Y)
			if i >= 0 {
				if m.models.Selected() == i && time.Since(m.lastClick) <= sessionDoubleClickThreshold {
					m.step = localReady
				}
				m.models.SetSelected(i)
				m.lastClick = time.Now()
			}
		}
	}
	return nil
}

func (m *LocalSetup) edit(msg tea.Msg) Action {
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if cmd != nil {
		return ActionCmd{cmd}
	}
	return nil
}
