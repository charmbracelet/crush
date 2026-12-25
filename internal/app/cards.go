package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/session"
)

// addCard puts a plugin's card at the end of a session and returns its ID. It
// is a message of its own, like the result of a "!" command.
func (app *App) addCard(ctx context.Context, r lua.AddCard) (string, error) {
	if _, err := app.Sessions.Get(ctx, r.Session); errors.Is(err, session.ErrNotFound) {
		return "", fmt.Errorf("there is no session %q", r.Session)
	}
	if cfg := app.config.Config(); cfg != nil {
		ctx = redact.WithEnabled(ctx, cfg.Options.SecretsRedacted())
	}
	msg, err := app.Messages.Create(ctx, r.Session, message.CreateMessageParams{
		Role:  message.Plugin,
		Parts: []message.ContentPart{message.Card{Kind: r.Kind, Data: r.Data, Tell: redact.Secrets(ctx, r.Tell)}},
	})
	return msg.ID, err
}

// updateCard changes the data of a plugin's card.
func (app *App) updateCard(ctx context.Context, plugin, id string, data json.RawMessage) error {
	msg, err := app.pluginCard(ctx, plugin, id)
	if err != nil {
		return err
	}
	for i, part := range msg.Parts {
		if card, ok := part.(message.Card); ok {
			card.Data = data
			msg.Parts[i] = card
		}
	}
	return app.Messages.Update(ctx, msg)
}

// removeCard deletes a plugin's card.
func (app *App) removeCard(ctx context.Context, plugin, id string) error {
	if _, err := app.pluginCard(ctx, plugin, id); err != nil {
		return err
	}
	return app.Messages.Delete(ctx, id)
}

// pluginCard returns the message with a card of the plugin's. Plugins get at
// no other message this way.
func (app *App) pluginCard(ctx context.Context, plugin, id string) (message.Message, error) {
	msg, err := app.Messages.Get(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return message.Message{}, err
	}
	if card, _ := msg.Card(); !strings.HasPrefix(card.Kind, plugin+"/") {
		return message.Message{}, errors.New("this plugin has no card with that id")
	}
	return msg, nil
}
