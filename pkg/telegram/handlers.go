package telegram

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/alessio-perugini/f1calendarbot/pkg/f1calendar"
)

const (
	helpMessage = "Hello, I'm a bot that helps you follow the F1 calendar.\n\n" +
		"/subscribe - get an alert 10 minutes before every session\n" +
		"/unsubscribe - stop the alerts\n" +
		"/nextrace - show the next race week"
	errorMessage = "Something went wrong, please try again later."
	timezoneHelp = "Use /timezone Area/City to set your time zone, or /timezone reset to use the bot default."
)

type Subscriber interface {
	Subscribe(ctx context.Context, id int64, chatType string) error
	Unsubscribe(ctx context.Context, id int64) error
}

type TimezonePreferences interface {
	GetTimezone(ctx context.Context, id int64) (string, error)
	SetTimezone(ctx context.Context, id int64, timezone string) error
	ResetTimezone(ctx context.Context, id int64) error
}

type Handlers struct {
	subscriber         Subscriber
	timezonePrefs      TimezonePreferences
	raceWeekRepository f1calendar.RaceWeekRepository
}

func NewTelegramBotHandlers(subscriber Subscriber, timezonePrefs TimezonePreferences, raceWeekRepository f1calendar.RaceWeekRepository) *Handlers {
	return &Handlers{
		subscriber:         subscriber,
		timezonePrefs:      timezonePrefs,
		raceWeekRepository: raceWeekRepository,
	}
}

func (t *Handlers) RegisterHandlers(b *bot.Bot) {
	b.RegisterHandlerMatchFunc(matchCommand("unsubscribe"), HandleOnUnsubscribe(t.subscriber))
	b.RegisterHandlerMatchFunc(matchCommand("subscribe"), HandleOnSubscribe(t.subscriber))
	b.RegisterHandlerMatchFunc(matchCommand("nextrace"), HandleOnRaceWeek(t.raceWeekRepository, t.timezonePrefs))
	b.RegisterHandlerMatchFunc(matchCommand("timezone"), HandleOnTimezone(t.timezonePrefs))
}

// matchCommand matches "/<cmd>" and "/<cmd>@botname" in private chats, groups and channels.
func matchCommand(cmd string) bot.MatchFunc {
	return func(update *models.Update) bool {
		msg := getMessage(update)
		if msg == nil {
			return false
		}
		fields := strings.Fields(msg.Text)
		if len(fields) == 0 {
			return false
		}
		name, _, _ := strings.Cut(fields[0], "@")
		return name == "/"+cmd
	}
}

func HandleDefault() bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		msg := getMessage(update)
		if msg == nil || msg.Text == "" {
			return
		}
		// in groups and channels only answer unknown commands, not every message
		if msg.Chat.Type != models.ChatTypePrivate && !strings.HasPrefix(msg.Text, "/") {
			return
		}
		text := helpMessage
		if msg.Chat.Type == models.ChatTypePrivate {
			text += "\n/timezone - set or reset your time zone"
		}
		reply(ctx, b, msg.Chat.ID, text, "")
	}
}

func HandleOnSubscribe(subscriber Subscriber) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		msg := getMessage(update)
		if msg == nil {
			return
		}
		text := "You have been subscribed successfully!"
		if err := subscriber.Subscribe(ctx, msg.Chat.ID, string(msg.Chat.Type)); err != nil {
			slog.ErrorContext(ctx, "unable to subscribe", slog.Int64("chat_id", msg.Chat.ID), slog.Any("error", err))
			text = errorMessage
		}
		reply(ctx, b, msg.Chat.ID, text, "")
	}
}

func HandleOnUnsubscribe(subscriber Subscriber) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		msg := getMessage(update)
		if msg == nil {
			return
		}
		text := "You have been unsubscribed successfully!"
		if err := subscriber.Unsubscribe(ctx, msg.Chat.ID); err != nil {
			slog.ErrorContext(ctx, "unable to unsubscribe", slog.Int64("chat_id", msg.Chat.ID), slog.Any("error", err))
			text = errorMessage
		}
		reply(ctx, b, msg.Chat.ID, text, "")
	}
}

func HandleOnTimezone(prefs TimezonePreferences) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		msg := getMessage(update)
		if msg == nil {
			return
		}
		if msg.Chat.Type != models.ChatTypePrivate {
			reply(ctx, b, msg.Chat.ID, "Set your time zone in a private chat with me.", "")
			return
		}
		fields := strings.Fields(msg.Text)
		if len(fields) != 2 {
			reply(ctx, b, msg.Chat.ID, timezoneHelp, "")
			return
		}

		var text string
		var err error
		zone := fields[1]
		if strings.EqualFold(zone, "reset") {
			err = prefs.ResetTimezone(ctx, msg.Chat.ID)
			text = "Your time zone has been reset to the bot default."
		} else {
			loc, loadErr := time.LoadLocation(zone)
			if loadErr != nil || loc == time.Local {
				reply(ctx, b, msg.Chat.ID, "Unknown time zone. "+timezoneHelp, "")
				return
			}
			err = prefs.SetTimezone(ctx, msg.Chat.ID, zone)
			text = "Your time zone is now " + zone + "."
		}
		if err != nil {
			slog.ErrorContext(ctx, "unable to update time zone", slog.Int64("chat_id", msg.Chat.ID), slog.Any("error", err))
			text = errorMessage
		}
		reply(ctx, b, msg.Chat.ID, text, "")
	}
}

func HandleOnRaceWeek(raceWeekRepository f1calendar.RaceWeekRepository, prefs TimezonePreferences) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		msg := getMessage(update)
		if msg == nil {
			return
		}
		text, parseMode := "No race available.", models.ParseMode("")
		rw, err := raceWeekRepository.GetRaceWeek(ctx)
		switch {
		case err != nil:
			slog.ErrorContext(ctx, "unable to get race week", slog.Any("error", err))
			text = errorMessage
		case rw != nil:
			var loc *time.Location
			if msg.Chat.Type == models.ChatTypePrivate {
				zone, err := prefs.GetTimezone(ctx, msg.Chat.ID)
				if err != nil {
					slog.WarnContext(ctx, "unable to read time zone", slog.Int64("chat_id", msg.Chat.ID), slog.Any("error", err))
				} else if zone != "" && zone != "Local" {
					// Use the configured default if a saved zone is no longer available.
					loc, _ = time.LoadLocation(zone)
				}
			}
			text, parseMode = rw.FormatIn(loc), models.ParseModeHTML
		}
		reply(ctx, b, msg.Chat.ID, text, parseMode)
	}
}

func getMessage(update *models.Update) *models.Message {
	if update.Message != nil {
		return update.Message
	}
	return update.ChannelPost
}

func reply(ctx context.Context, b *bot.Bot, chatID int64, text string, parseMode models.ParseMode) {
	if err := sendMessage(ctx, b, chatID, text, parseMode); err != nil {
		slog.ErrorContext(ctx, "unable to reply", slog.Int64("chat_id", chatID), slog.Any("error", err))
	}
}
