package f1calendar

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/alessio-perugini/f1calendarbot/pkg/subscription"
)

const (
	subscribersAttempts = 3
	subscribersBackoff  = 2 * time.Second
	// telegram allows ~30 messages per second across chats
	broadcastInterval = 40 * time.Millisecond
)

type MessageSender interface {
	SendMessageTo(ctx context.Context, chatID int64, message string)
}

type SubscribersLister interface {
	GetAllSubscribedChats(ctx context.Context) ([]subscription.Chat, error)
}

// SessionReminder holds the session and its absolute start time until broadcast.
type SessionReminder struct {
	Location string
	Session  SessionToBeDone
}

func (r SessionReminder) message(timezone string) string {
	startsAt := r.Session.Time
	if timezone != "" && timezone != "Local" {
		if zone, err := time.LoadLocation(timezone); err == nil {
			startsAt = startsAt.In(zone)
		}
	}
	return fmt.Sprintf("%s %s starts at %s!", r.Location, r.Session.DisplayName(), startsAt.Format("15:04"))
}

type AlertFn func(ctx context.Context, reminder SessionReminder)

// SendTelegramAlert broadcasts a reminder in each subscribed chat's time zone.
func SendTelegramAlert(tg MessageSender, subscribers SubscribersLister) AlertFn {
	return sendAlert(tg, subscribers, subscribersBackoff)
}

func sendAlert(tg MessageSender, subscribers SubscribersLister, backoff time.Duration) AlertFn {
	return func(ctx context.Context, reminder SessionReminder) {
		chats, err := getSubscribers(ctx, subscribers, backoff)
		if err != nil {
			slog.ErrorContext(ctx, "alert not sent: unable to get subscribers", slog.Any("error", err))
			return
		}
		for i, chat := range chats {
			if i > 0 && !sleep(ctx, broadcastInterval) {
				return
			}
			tg.SendMessageTo(ctx, chat.ID, reminder.message(chat.Timezone))
		}
	}
}

func getSubscribers(ctx context.Context, subscribers SubscribersLister, backoff time.Duration) ([]subscription.Chat, error) {
	var err error
	for attempt := range subscribersAttempts {
		if attempt > 0 && !sleep(ctx, time.Duration(attempt)*backoff) {
			return nil, ctx.Err()
		}
		var chats []subscription.Chat
		if chats, err = subscribers.GetAllSubscribedChats(ctx); err == nil {
			return chats, nil
		}
		slog.WarnContext(ctx, "unable to get subscribers", slog.Int("attempt", attempt+1), slog.Any("error", err))
	}
	return nil, err
}

// sleep waits for d and reports false if ctx was cancelled first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

type Alert struct {
	fn       AlertFn
	messages chan messageToBeFired
}

func NewAlert(fn AlertFn) *Alert {
	return &Alert{
		fn:       fn,
		messages: make(chan messageToBeFired),
	}
}

type messageToBeFired struct {
	Reminder SessionReminder
	Time     time.Time
}

func (m messageToBeFired) equal(other messageToBeFired) bool {
	return m.Time.Equal(other.Time) && m.Reminder.Location == other.Reminder.Location &&
		m.Reminder.Session.Name == other.Reminder.Session.Name && m.Reminder.Session.Time.Equal(other.Reminder.Session.Time)
}

// Push schedules reminder at t, replacing the previously scheduled reminder.
func (a *Alert) Push(ctx context.Context, t time.Time, reminder SessionReminder) {
	select {
	case a.messages <- messageToBeFired{Reminder: reminder, Time: t}:
	case <-ctx.Done():
	}
}

// Start fires the scheduled messages until ctx is cancelled.
func (a *Alert) Start(ctx context.Context) {
	var nextMessage messageToBeFired
	var timer *time.Timer

	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		select {
		case msg := <-a.messages:
			if timer != nil && nextMessage.equal(msg) {
				continue
			}
			nextMessage = msg
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(time.Until(msg.Time), func() { a.fn(ctx, msg.Reminder) })
		case <-ctx.Done():
			return
		}
	}
}
