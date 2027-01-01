package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/google/uuid"
	"github.com/zeebo/xxh3"
)

// ErrNotFound is returned when a session does not exist.
var ErrNotFound = errors.New("session not found")

// ErrEmptyTitle is returned when renaming a session to a blank title.
var ErrEmptyTitle = errors.New("title is required")

type TodoStatus string

const (
	TodoStatusPending    TodoStatus = "pending"
	TodoStatusInProgress TodoStatus = "in_progress"
	TodoStatusCompleted  TodoStatus = "completed"
)

// HashID returns the XXH3 hash of a session ID (UUID) as a hex string.
func HashID(id string) string {
	h := xxh3.New()
	h.WriteString(id)
	return fmt.Sprintf("%x", h.Sum(nil))
}

type Todo struct {
	Content    string     `json:"content"`
	Status     TodoStatus `json:"status"`
	ActiveForm string     `json:"active_form"`
	// Blocked is what the agent needs from the user before it can go on.
	Blocked string `json:"blocked,omitempty"`
}

// BlockedReason returns what the agent needs from the user, or "" when it
// is not blocked.
func BlockedReason(todos []Todo) string {
	for _, todo := range todos {
		if todo.Status != TodoStatusCompleted && todo.Blocked != "" {
			return todo.Blocked
		}
	}
	return ""
}

// Unblock returns todos with nothing waiting on the user.
func Unblock(todos []Todo) []Todo {
	todos = slices.Clone(todos)
	for i := range todos {
		todos[i].Blocked = ""
	}
	return todos
}

// CurrentTodo returns the index of the item being worked on: the one in
// progress, else the first open one, else -1.
func CurrentTodo(todos []Todo) int {
	open := -1
	for i, todo := range todos {
		switch {
		case todo.Status == TodoStatusInProgress:
			return i
		case todo.Status != TodoStatusCompleted && open < 0:
			open = i
		}
	}
	return open
}

// HasIncompleteTodos returns true if there are any non-completed todos.
func HasIncompleteTodos(todos []Todo) bool {
	for _, todo := range todos {
		if todo.Status != TodoStatusCompleted {
			return true
		}
	}
	return false
}

type Session struct {
	ID               string
	ParentSessionID  string
	Title            string
	MessageCount     int64
	PromptTokens     int64
	CompletionTokens int64
	EstimatedUsage   bool
	SummaryMessageID string
	// SummaryCutMessageID is the first message the checkpoint left untouched.
	// Everything before it was folded into the summary; everything from it on
	// still goes to the model verbatim. Empty when a checkpoint replaced the
	// whole transcript.
	SummaryCutMessageID string
	// PrevSummaryMessageID and PrevSummaryCutMessageID hold the checkpoint
	// that was active before the current one, so undo restores it instead of
	// falling all the way back to the raw history.
	PrevSummaryMessageID    string
	PrevSummaryCutMessageID string
	Cost                    float64
	Todos                   []Todo
	Channel                 string
	CreatedAt               int64
	UpdatedAt               int64
}

type Service interface {
	pubsub.Subscriber[Session]
	Create(ctx context.Context, title string) (Session, error)
	CreateTitleSession(ctx context.Context, parentSessionID string) (Session, error)
	CreateTaskSession(ctx context.Context, toolCallID, parentSessionID, title string) (Session, error)
	Get(ctx context.Context, id string) (Session, error)
	GetLast(ctx context.Context) (Session, error)
	List(ctx context.Context) ([]Session, error)
	// Save writes session and adds addedCost to the stored cost. It ignores
	// session.Cost, so a cost recorded meanwhile survives.
	Save(ctx context.Context, session Session, addedCost float64) (Session, error)
	// SaveCheckpoint writes only session's checkpoint pointers and token
	// counters, so a rename or cost recorded meanwhile survives.
	SaveCheckpoint(ctx context.Context, session Session) (Session, error)
	AddCost(ctx context.Context, id string, cost float64) (Session, error)
	// RollUpCost charges every parent in the tree sessionID belongs to for
	// what its subagents spent, up to the top session. Each session holds
	// what it still owes its parent, and that is cleared in the same
	// transaction as the charge. So runs may overlap or repeat this call, and
	// what a killed Crush left unbilled is picked up by the next one.
	RollUpCost(ctx context.Context, sessionID string) error
	// SetTodos writes only the todos, so a cost added meanwhile survives.
	SetTodos(ctx context.Context, id string, todos []Todo) (Session, error)
	SetChannel(ctx context.Context, sessionID, channel string) (Session, error)
	UpdateTitleAndUsage(ctx context.Context, sessionID, title string, promptTokens, completionTokens int64, cost float64) error
	Rename(ctx context.Context, id string, title string) (Session, error)
	Delete(ctx context.Context, id string) error
	// Close stops the reclaiming of deleted sessions' space that is still
	// pending, and waits for one in progress. The database must stay open
	// until it returns.
	Close()
	MCPDisabledServers(ctx context.Context) ([]string, error)
	SetMCPServerDisabled(ctx context.Context, name string, disabled bool) error
	MCPServersEnabled(ctx context.Context) ([]string, error)
	SkillsDisabled(ctx context.Context) ([]string, error)
	SetSkillDisabled(ctx context.Context, name string, disabled, configDisabled bool) error
	SkillsEnabled(ctx context.Context) ([]string, error)

	// Agent tool session management
	CreateAgentToolSessionID(messageID, toolCallID string) string
	ParseAgentToolSessionID(sessionID string) (messageID string, toolCallID string, ok bool)
	IsAgentToolSession(sessionID string) bool
}

type service struct {
	*pubsub.Broker[Session]
	db *sql.DB
	q  *db.Queries

	// Estimated usage stays in memory so fetch-modify-save paths (e.g.,
	// updating todos or parent-session cost) do not rebuild a session from
	// SQLite and incorrectly clear the UI "~" marker.
	estimatedUsageMu sync.RWMutex
	estimatedUsage   map[string]bool

	// reclaimMu guards the fields below, which coalesce [db.Reclaim] runs.
	reclaimMu       sync.Mutex
	reclaimInterval time.Duration
	lastReclaim     time.Time
	reclaimTimer    *time.Timer
	closed          bool
}

// defaultReclaimInterval is how long deleting sessions waits between runs of
// [db.Reclaim].
const defaultReclaimInterval = 5 * time.Second

func (s *service) Create(ctx context.Context, title string) (Session, error) {
	dbSession, err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID:    uuid.New().String(),
		Title: title,
	})
	if err != nil {
		return Session{}, err
	}
	session := s.fromDBItem(dbSession)
	s.Publish(pubsub.CreatedEvent, session)
	event.SessionCreated()
	return session, nil
}

func (s *service) CreateTaskSession(ctx context.Context, toolCallID, parentSessionID, title string) (Session, error) {
	dbSession, err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID:              toolCallID,
		ParentSessionID: sql.NullString{String: parentSessionID, Valid: true},
		Title:           title,
	})
	if err != nil {
		return Session{}, err
	}
	session := s.fromDBItem(dbSession)
	s.Publish(pubsub.CreatedEvent, session)
	return session, nil
}

func (s *service) CreateTitleSession(ctx context.Context, parentSessionID string) (Session, error) {
	dbSession, err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID:              "title-" + parentSessionID,
		ParentSessionID: sql.NullString{String: parentSessionID, Valid: true},
		Title:           "Generate a title",
	})
	if err != nil {
		return Session{}, err
	}
	session := s.fromDBItem(dbSession)
	s.Publish(pubsub.CreatedEvent, session)
	return session, nil
}

func (s *service) Delete(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	qtx := s.q.WithTx(tx)

	dbSession, err := qtx.GetSessionByID(ctx, id)
	if err != nil {
		return notFound(err)
	}

	// Sub-agent sessions point at their parent without a foreign key, so
	// they have to be removed explicitly or they (and their messages and
	// file history) would stay in the database with nothing referencing
	// them.
	descendants, err := qtx.ListDescendantSessionIDs(ctx, sql.NullString{String: dbSession.ID, Valid: true})
	if err != nil {
		return fmt.Errorf("listing child sessions: %w", err)
	}
	ids := make([]string, 0, len(descendants)+1)
	ids = append(ids, dbSession.ID)
	for _, childID := range descendants {
		if childID != dbSession.ID {
			ids = append(ids, childID)
		}
	}

	for _, sessionID := range ids {
		if err = qtx.DeleteSessionMessages(ctx, sessionID); err != nil {
			return fmt.Errorf("deleting session messages: %w", err)
		}
		if err = qtx.DeleteSessionFiles(ctx, sessionID); err != nil {
			return fmt.Errorf("deleting session files: %w", err)
		}
		if err = qtx.DeleteSession(ctx, sessionID); err != nil {
			return fmt.Errorf("deleting session: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", err)
	}

	session := s.fromDBItem(dbSession)
	for _, sessionID := range ids {
		s.clearEstimatedUsageState(sessionID)
	}
	// Only the requested session is announced, as before; its child
	// sessions are only ever reached through it.
	s.Publish(pubsub.DeletedEvent, session)
	event.SessionDeleted()

	s.reclaim(ctx)
	return nil
}

// reclaim returns the space of deleted sessions to the file system. Doing
// that after every delete makes deleting many sessions slow, so a delete
// reclaims right away only when none did within the reclaim interval, and
// otherwise leaves one run for the end of that interval to cover the deletes
// in between. The rows are gone either way, so a failure to shrink the file
// is only logged.
func (s *service) reclaim(ctx context.Context) {
	s.reclaimMu.Lock()
	defer s.reclaimMu.Unlock()

	if s.closed || s.reclaimTimer != nil {
		return
	}
	if wait := s.reclaimInterval - time.Since(s.lastReclaim); wait > 0 {
		s.reclaimTimer = time.AfterFunc(wait, s.reclaimLater)
		return
	}
	s.reclaimLocked(ctx)
}

func (s *service) Close() {
	s.reclaimMu.Lock()
	defer s.reclaimMu.Unlock()

	s.closed = true
	if s.reclaimTimer != nil {
		s.reclaimTimer.Stop()
		s.reclaimTimer = nil
	}
}

func (s *service) reclaimLater() {
	s.reclaimMu.Lock()
	defer s.reclaimMu.Unlock()

	s.reclaimTimer = nil
	if s.closed {
		return
	}
	s.reclaimLocked(context.Background())
}

func (s *service) reclaimLocked(ctx context.Context) {
	if err := db.Reclaim(ctx, s.db); err != nil {
		slog.Warn("Failed to reclaim space after deleting sessions", "error", err)
	}
	s.lastReclaim = time.Now()
}

func (s *service) Get(ctx context.Context, id string) (Session, error) {
	dbSession, err := s.q.GetSessionByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	if err != nil {
		return Session{}, notFound(err)
	}
	session := s.fromDBItem(dbSession)
	s.applyEstimatedUsageState(&session)
	return session, nil
}

func (s *service) GetLast(ctx context.Context) (Session, error) {
	dbSession, err := s.q.GetLastSession(ctx)
	if err != nil {
		return Session{}, err
	}
	session := s.fromDBItem(dbSession)
	s.applyEstimatedUsageState(&session)
	return session, nil
}

func (s *service) Save(ctx context.Context, session Session, addedCost float64) (Session, error) {
	todosJSON, err := marshalTodos(session.Todos)
	if err != nil {
		return Session{}, err
	}

	dbSession, err := s.q.UpdateSession(ctx, db.UpdateSessionParams{
		ID:                      session.ID,
		PromptTokens:            session.PromptTokens,
		CompletionTokens:        session.CompletionTokens,
		SummaryMessageID:        nullString(session.SummaryMessageID),
		SummaryCutMessageID:     nullString(session.SummaryCutMessageID),
		PrevSummaryMessageID:    nullString(session.PrevSummaryMessageID),
		PrevSummaryCutMessageID: nullString(session.PrevSummaryCutMessageID),
		AddedCost:               addedCost,
		Todos:                   nullString(todosJSON),
	})
	if err != nil {
		return Session{}, err
	}
	s.setEstimatedUsageState(session.ID, session.EstimatedUsage)
	return s.publishUpdated(dbSession), nil
}

func (s *service) SaveCheckpoint(ctx context.Context, session Session) (Session, error) {
	dbSession, err := s.q.SetSessionCheckpoint(ctx, db.SetSessionCheckpointParams{
		ID:                      session.ID,
		SummaryMessageID:        nullString(session.SummaryMessageID),
		SummaryCutMessageID:     nullString(session.SummaryCutMessageID),
		PrevSummaryMessageID:    nullString(session.PrevSummaryMessageID),
		PrevSummaryCutMessageID: nullString(session.PrevSummaryCutMessageID),
		PromptTokens:            session.PromptTokens,
		CompletionTokens:        session.CompletionTokens,
	})
	if err != nil {
		return Session{}, notFound(err)
	}
	s.setEstimatedUsageState(session.ID, session.EstimatedUsage)
	return s.publishUpdated(dbSession), nil
}

func (s *service) AddCost(ctx context.Context, id string, cost float64) (Session, error) {
	dbSession, err := s.q.AddSessionCost(ctx, db.AddSessionCostParams{ID: id, Cost: cost})
	if err != nil {
		return Session{}, notFound(err)
	}
	return s.publishUpdated(dbSession), nil
}

func (s *service) RollUpCost(ctx context.Context, sessionID string) error {
	// Most calls find nothing owed. Look before taking the write lock, which
	// another process may hold for long, whatever ctx says.
	tree, err := s.q.ListSessionTreeUnbilled(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("listing unbilled costs: %w", err)
	}
	if len(tree) == 0 {
		return ErrNotFound
	}
	if !slices.ContainsFunc(tree, func(row db.ListSessionTreeUnbilledRow) bool {
		return row.ParentSessionID.Valid && row.UnbilledCost != 0
	}) {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	qtx := s.q.WithTx(tx)
	if tree, err = qtx.ListSessionTreeUnbilled(ctx, sessionID); err != nil {
		return fmt.Errorf("listing unbilled costs: %w", err)
	}
	// Children come first, so what they owe reaches the top in one pass.
	charges := make(map[string]float64)
	var charged []db.Session
	for _, row := range tree {
		charge := charges[row.ID]
		if charge != 0 {
			parent, err := qtx.AddSessionCost(ctx, db.AddSessionCostParams{ID: row.ID, Cost: charge})
			if err != nil {
				return fmt.Errorf("charging session: %w", err)
			}
			charged = append(charged, parent)
		}
		// A charge is a cost like any other, so it is owed one level up.
		owed := row.UnbilledCost + charge
		if !row.ParentSessionID.Valid || owed == 0 {
			continue
		}
		charges[row.ParentSessionID.String] += owed
		if err := qtx.MarkSessionBilled(ctx, row.ID); err != nil {
			return fmt.Errorf("marking session billed: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", err)
	}
	for _, parent := range charged {
		s.publishUpdated(parent)
	}
	return nil
}

func (s *service) SetTodos(ctx context.Context, id string, todos []Todo) (Session, error) {
	todosJSON, err := marshalTodos(todos)
	if err != nil {
		return Session{}, err
	}
	dbSession, err := s.q.SetSessionTodos(ctx, db.SetSessionTodosParams{ID: id, Todos: nullString(todosJSON)})
	if err != nil {
		return Session{}, notFound(err)
	}
	return s.publishUpdated(dbSession), nil
}

// publishUpdated announces an updated row and returns it as a Session.
func (s *service) publishUpdated(row db.Session) Session {
	session := s.fromDBItem(row)
	s.applyEstimatedUsageState(&session)
	s.Publish(pubsub.UpdatedEvent, session)
	return session
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func (s *service) SetChannel(ctx context.Context, sessionID, channel string) (Session, error) {
	dbSession, err := s.q.SetSessionChannel(ctx, db.SetSessionChannelParams{
		ID:      sessionID,
		Channel: nullString(channel),
	})
	if err != nil {
		return Session{}, err
	}
	return s.publishUpdated(dbSession), nil
}

// UpdateTitleAndUsage updates only the title and usage fields atomically.
// This is safer than fetching, modifying, and saving the entire session.
func (s *service) UpdateTitleAndUsage(ctx context.Context, sessionID, title string, promptTokens, completionTokens int64, cost float64) error {
	if err := s.q.UpdateSessionTitleAndUsage(ctx, db.UpdateSessionTitleAndUsageParams{
		ID:               sessionID,
		Title:            title,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		Cost:             cost,
	}); err != nil {
		return err
	}
	s.publishSessionUpdate(ctx, sessionID)
	return nil
}

// ValidateTitle returns ErrEmptyTitle if title is empty or only whitespace.
func ValidateTitle(title string) error {
	if strings.TrimSpace(title) == "" {
		return ErrEmptyTitle
	}
	return nil
}

// Rename updates only the title of a session without touching updated_at or
// usage fields.
func (s *service) Rename(ctx context.Context, id string, title string) (Session, error) {
	if err := ValidateTitle(title); err != nil {
		return Session{}, err
	}
	dbSession, err := s.q.RenameSession(ctx, db.RenameSessionParams{
		ID:    id,
		Title: title,
	})
	if err != nil {
		return Session{}, notFound(err)
	}
	return s.publishUpdated(dbSession), nil
}

// notFound wraps sql.ErrNoRows so it also matches [ErrNotFound].
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

func (s *service) List(ctx context.Context) ([]Session, error) {
	dbSessions, err := s.q.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, len(dbSessions))
	for i, dbSession := range dbSessions {
		sessions[i] = s.fromDBItem(dbSession)
		s.applyEstimatedUsageState(&sessions[i])
	}
	return sessions, nil
}

// publishSessionUpdate re-fetches a session and publishes an UpdatedEvent so
// that UI subscribers reflect title or usage changes.
func (s *service) publishSessionUpdate(ctx context.Context, sessionID string) {
	session, err := s.Get(ctx, sessionID)
	if err != nil {
		slog.Error("Failed to re-fetch session for event publish", "error", err, "sessionID", sessionID)
		return
	}
	s.Publish(pubsub.UpdatedEvent, session)
}

func (s *service) applyEstimatedUsageState(session *Session) {
	s.estimatedUsageMu.RLock()
	session.EstimatedUsage = s.estimatedUsage[session.ID]
	s.estimatedUsageMu.RUnlock()
}

func (s *service) setEstimatedUsageState(sessionID string, estimatedUsage bool) {
	s.estimatedUsageMu.Lock()
	defer s.estimatedUsageMu.Unlock()
	if estimatedUsage {
		s.estimatedUsage[sessionID] = true
		return
	}
	delete(s.estimatedUsage, sessionID)
}

func (s *service) clearEstimatedUsageState(sessionID string) {
	s.estimatedUsageMu.Lock()
	delete(s.estimatedUsage, sessionID)
	s.estimatedUsageMu.Unlock()
}

func (s *service) fromDBItem(item db.Session) Session {
	todos, err := unmarshalTodos(item.Todos.String)
	if err != nil {
		slog.Error("Failed to unmarshal todos", "session_id", item.ID, "error", err)
	}
	return Session{
		ID:               item.ID,
		ParentSessionID:  item.ParentSessionID.String,
		Title:            item.Title,
		MessageCount:     item.MessageCount,
		PromptTokens:     item.PromptTokens,
		CompletionTokens: item.CompletionTokens,
		SummaryMessageID: item.SummaryMessageID.String,
		// Deliberately not the column name: keep the domain field adjacent to
		// the checkpoint it belongs to.
		SummaryCutMessageID:     item.SummaryCutMessageID.String,
		PrevSummaryMessageID:    item.PrevSummaryMessageID.String,
		PrevSummaryCutMessageID: item.PrevSummaryCutMessageID.String,
		Cost:                    item.Cost,
		Todos:                   todos,
		Channel:                 item.Channel.String,
		CreatedAt:               item.CreatedAt,
		UpdatedAt:               item.UpdatedAt,
	}
}

func marshalTodos(todos []Todo) (string, error) {
	if len(todos) == 0 {
		return "", nil
	}
	data, err := json.Marshal(todos)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func unmarshalTodos(data string) ([]Todo, error) {
	if data == "" {
		return []Todo{}, nil
	}
	var todos []Todo
	if err := json.Unmarshal([]byte(data), &todos); err != nil {
		return []Todo{}, err
	}
	return todos, nil
}

// MCPDisabledServers returns the MCP servers disabled for this
// repository. The database is scoped to the project, so the override set
// is shared by every session in the repository, including subagent
// sessions. New repositories start empty and follow the config.
func (s *service) MCPDisabledServers(ctx context.Context) ([]string, error) {
	return s.q.ListMCPDisabledServers(ctx)
}

// SetMCPServerDisabled adds or removes a repository-scoped MCP override.
// Enabling a config-disabled server also records an enabled override so the
// runtime start survives a restart; the override is removed when the server
// is disabled again.
func (s *service) SetMCPServerDisabled(ctx context.Context, name string, disabled bool) error {
	var err error
	if disabled {
		err = s.q.InsertMCPDisabledServer(ctx, name)
	} else {
		err = s.q.DeleteMCPDisabledServer(ctx, name)
	}
	if err != nil {
		return err
	}
	if disabled {
		return s.q.DeleteMCPEnabledServer(ctx, name)
	}
	return s.q.InsertMCPEnabledServer(ctx, name)
}

// MCPServersEnabled returns the MCP servers with a repository-scoped
// enabled override: config-disabled servers the user enabled for this
// repository. Startup force-starts them so the override survives restarts.
func (s *service) MCPServersEnabled(ctx context.Context) ([]string, error) {
	return s.q.ListMCPEnabledServers(ctx)
}

// HasMCPOverride reports whether the named MCP server has a
// repository-scoped override, which takes precedence over the config.
func HasMCPOverride(ctx context.Context, s Service, name string) (bool, error) {
	disabled, err := s.MCPDisabledServers(ctx)
	if err != nil {
		return false, err
	}
	enabled, err := s.MCPServersEnabled(ctx)
	if err != nil {
		return false, err
	}
	return slices.Contains(disabled, name) || slices.Contains(enabled, name), nil
}

// SkillsDisabled returns the skills disabled for this repository.
// Same semantics as MCPDisabledServers: project-scoped, shared by every
// session in the repository.
func (s *service) SkillsDisabled(ctx context.Context) ([]string, error) {
	return s.q.ListSkillsDisabled(ctx)
}

// SetSkillDisabled adds or removes a repository-scoped skill override.
// Enabling a config-disabled skill records an enabled override so it
// stays enabled across restarts. Enabling a skill the config does not
// disable records none, so a later config disable still applies here.
func (s *service) SetSkillDisabled(ctx context.Context, name string, disabled, configDisabled bool) error {
	var err error
	if disabled {
		err = s.q.InsertSkillsDisabled(ctx, name)
	} else {
		err = s.q.DeleteSkillsDisabled(ctx, name)
	}
	if err != nil {
		return err
	}
	if !disabled && configDisabled {
		return s.q.InsertSkillsEnabled(ctx, name)
	}
	return s.q.DeleteSkillsEnabled(ctx, name)
}

// SkillsEnabled returns the skills with a repository-scoped enabled
// override: config-disabled skills the user enabled for this repository.
func (s *service) SkillsEnabled(ctx context.Context) ([]string, error) {
	return s.q.ListSkillsEnabled(ctx)
}

// ListSkillOverrides reads the repository-scoped skill toggle overrides
// straight from the database, for callers that need them before the
// session service exists (skills discovery at workspace startup). An
// error on either side leaves both overrides empty: partial data could
// contradict itself.
func ListSkillOverrides(ctx context.Context, conn *sql.DB) (disabled, enabled []string, err error) {
	q := db.New(conn)
	if disabled, err = q.ListSkillsDisabled(ctx); err != nil {
		return nil, nil, err
	}
	if enabled, err = q.ListSkillsEnabled(ctx); err != nil {
		return nil, nil, err
	}
	return disabled, enabled, nil
}

func NewService(q *db.Queries, conn *sql.DB) Service {
	broker := pubsub.NewBroker[Session]()
	return &service{
		Broker:         broker,
		db:             conn,
		q:              q,
		estimatedUsage: make(map[string]bool),

		reclaimInterval: defaultReclaimInterval,
	}
}

// CreateAgentToolSessionID creates a session ID for agent tool sessions using the format "messageID$$toolCallID"
func (s *service) CreateAgentToolSessionID(messageID, toolCallID string) string {
	return fmt.Sprintf("%s$$%s", messageID, toolCallID)
}

// ParseAgentToolSessionID parses an agent tool session ID into its components
func (s *service) ParseAgentToolSessionID(sessionID string) (messageID string, toolCallID string, ok bool) {
	parts := strings.Split(sessionID, "$$")
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// IsAgentToolSession checks if a session ID follows the agent tool session format
func (s *service) IsAgentToolSession(sessionID string) bool {
	_, _, ok := s.ParseAgentToolSessionID(sessionID)
	return ok
}
