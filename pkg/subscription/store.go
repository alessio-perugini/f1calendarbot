package subscription

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Chat is a subscribed chat and its optional time zone preference.
type Chat struct {
	ID       int64
	Timezone string
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) Subscribe(ctx context.Context, id int64, chatType string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO subscribers(telegram_id, telegram_chat_type) VALUES (?, ?)
		ON CONFLICT (telegram_id) DO UPDATE SET telegram_chat_type = excluded.telegram_chat_type`,
		id, chatType,
	)
	if err != nil {
		return fmt.Errorf("subscribing chat %d: %w", id, err)
	}
	return nil
}

func (s *Store) Unsubscribe(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM subscribers WHERE telegram_id = ?`, id); err != nil {
		return fmt.Errorf("unsubscribing chat %d: %w", id, err)
	}
	return nil
}

// Migrate moves a subscription to the new chat id telegram assigns when a group
// is upgraded to a supergroup. An existing row for the new id is replaced.
func (s *Store) Migrate(ctx context.Context, oldID, newID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE OR REPLACE subscribers SET telegram_id = ?, telegram_chat_type = 'supergroup' WHERE telegram_id = ?`,
		newID, oldID,
	)
	if err != nil {
		return fmt.Errorf("migrating chat %d to %d: %w", oldID, newID, err)
	}
	return nil
}

// GetTimezone returns the chat's preferred zone, or an empty string if unset.
func (s *Store) GetTimezone(ctx context.Context, id int64) (string, error) {
	var timezone string
	err := s.db.QueryRowContext(ctx, `SELECT timezone FROM chat_timezones WHERE telegram_id = ?`, id).Scan(&timezone)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading time zone for chat %d: %w", id, err)
	}
	return timezone, nil
}

func (s *Store) SetTimezone(ctx context.Context, id int64, timezone string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO chat_timezones(telegram_id, timezone) VALUES (?, ?)
		ON CONFLICT (telegram_id) DO UPDATE SET timezone = excluded.timezone`,
		id, timezone,
	)
	if err != nil {
		return fmt.Errorf("setting time zone for chat %d: %w", id, err)
	}
	return nil
}

func (s *Store) ResetTimezone(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM chat_timezones WHERE telegram_id = ?`, id); err != nil {
		return fmt.Errorf("resetting time zone for chat %d: %w", id, err)
	}
	return nil
}

func (s *Store) GetAllSubscribedChats(ctx context.Context) ([]Chat, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT s.telegram_id, COALESCE(t.timezone, '')
		FROM subscribers AS s
		LEFT JOIN chat_timezones AS t ON t.telegram_id = s.telegram_id
		    AND (s.telegram_chat_type = 'private' OR s.telegram_chat_type IS NULL)`,
	)
	if err != nil {
		return nil, fmt.Errorf("listing subscribed chats: %w", err)
	}
	defer rows.Close()

	var res []Chat
	for rows.Next() {
		var chat Chat
		if err := rows.Scan(&chat.ID, &chat.Timezone); err != nil {
			return nil, fmt.Errorf("scanning subscribed chat: %w", err)
		}
		res = append(res, chat)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating subscribed chats: %w", err)
	}
	return res, nil
}
