package f1calendar

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shoenig/test/must"

	"github.com/alessio-perugini/f1calendarbot/pkg/subscription"
)

func TestAlert(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		pushes []string
		want   []string
	}{
		{name: "fires scheduled message", pushes: []string{"a"}, want: []string{"a"}},
		{name: "duplicate push fires once", pushes: []string{"a", "a"}, want: []string{"a"}},
		{name: "new push replaces pending message", pushes: []string{"a", "b"}, want: []string{"b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var got []string
				alert := NewAlert(func(_ context.Context, reminder SessionReminder) {
					got = append(got, reminder.Location)
				})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go alert.Start(ctx)

				at := time.Now().Add(time.Minute)
				for _, name := range tt.pushes {
					alert.Push(ctx, at, SessionReminder{Location: name, Session: SessionToBeDone{Name: name, Time: at.Add(10 * time.Minute)}})
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				must.Eq(t, tt.want, got)
			})
		})
	}
}

func TestAlertDoesNotRepeatAnInstantRepresentedInAnotherZone(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var sent int
		alert := NewAlert(func(_ context.Context, _ SessionReminder) { sent++ })
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go alert.Start(ctx)

		at := time.Now().UTC().Add(time.Minute)
		reminder := SessionReminder{Location: "Monza", Session: SessionToBeDone{Name: "gp", Time: at.Add(10 * time.Minute)}}
		alert.Push(ctx, at, reminder)
		time.Sleep(time.Minute)
		synctest.Wait()
		must.Eq(t, 1, sent)

		zone := time.FixedZone("Rome", 3600)
		reminder.Session.Time = reminder.Session.Time.In(zone)
		alert.Push(ctx, at.In(zone), reminder)
		synctest.Wait()
		must.Eq(t, 1, sent)
	})
}

type fakeSender struct {
	sent     []int64
	messages []string
}

func (f *fakeSender) SendMessageTo(_ context.Context, chatID int64, message string) {
	f.sent = append(f.sent, chatID)
	f.messages = append(f.messages, message)
}

type fakeSubscribers struct {
	errs  []error
	chats []subscription.Chat
	calls int
}

func (f *fakeSubscribers) GetAllSubscribedChats(context.Context) ([]subscription.Chat, error) {
	f.calls++
	if len(f.errs) >= f.calls {
		return nil, f.errs[f.calls-1]
	}
	return f.chats, nil
}

func TestSendTelegramAlert(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	tests := []struct {
		name      string
		subs      *fakeSubscribers
		want      []int64
		wantCalls int
	}{
		{name: "broadcasts to every chat", subs: &fakeSubscribers{chats: []subscription.Chat{{ID: 1}, {ID: 2}}}, want: []int64{1, 2}, wantCalls: 1},
		{name: "retries transient db error", subs: &fakeSubscribers{errs: []error{boom}, chats: []subscription.Chat{{ID: 1}}}, want: []int64{1}, wantCalls: 2},
		{name: "gives up after max attempts", subs: &fakeSubscribers{errs: []error{boom, boom, boom}}, wantCalls: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sender := &fakeSender{}
			sendAlert(sender, tt.subs, time.Millisecond)(t.Context(), SessionReminder{Location: "Monza", Session: SessionToBeDone{Name: "gp", Time: time.Unix(0, 0)}})

			must.Eq(t, tt.want, sender.sent)
			must.Eq(t, tt.wantCalls, tt.subs.calls)
		})
	}
}

func TestSendTelegramAlertFormatsEachPrivateChatInItsOwnTimeZone(t *testing.T) {
	t.Parallel()

	startsAt := time.Date(2026, time.March, 29, 1, 5, 0, 0, time.UTC)
	reminder := SessionReminder{Location: "Monza", Session: SessionToBeDone{Name: "gp", Time: startsAt}}
	subscribers := &fakeSubscribers{chats: []subscription.Chat{
		{ID: 10, Timezone: "Europe/Rome"},
		{ID: 11, Timezone: "America/New_York"},
		{ID: 12},
		{ID: 13, Timezone: "Local"},
		{ID: 14, Timezone: "not/a-zone"},
	}}
	sender := &fakeSender{}

	sendAlert(sender, subscribers, 0)(t.Context(), reminder)

	must.Eq(t, []int64{10, 11, 12, 13, 14}, sender.sent)
	must.Eq(t, []string{
		"Monza Race starts at 03:05!",
		"Monza Race starts at 21:05!",
		"Monza Race starts at 01:05!",
		"Monza Race starts at 01:05!",
		"Monza Race starts at 01:05!",
	}, sender.messages)
}
