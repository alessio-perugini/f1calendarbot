package telegram

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/shoenig/test/must"

	"github.com/alessio-perugini/f1calendarbot/pkg/f1calendar"
)

func TestMatchCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		update *models.Update
		cmd    string
		want   bool
	}{
		{name: "private message", update: &models.Update{Message: &models.Message{Text: "/subscribe"}}, cmd: "subscribe", want: true},
		{name: "with bot name and args", update: &models.Update{Message: &models.Message{Text: "/nextrace@f1bot now"}}, cmd: "nextrace", want: true},
		{name: "channel post", update: &models.Update{ChannelPost: &models.Message{Text: "/subscribe"}}, cmd: "subscribe", want: true},
		{name: "unsubscribe is not subscribe", update: &models.Update{Message: &models.Message{Text: "/unsubscribe"}}, cmd: "subscribe"},
		{name: "prefix only", update: &models.Update{Message: &models.Message{Text: "/subscribed"}}, cmd: "subscribe"},
		{name: "no message", update: &models.Update{}, cmd: "subscribe"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			must.Eq(t, tt.want, matchCommand(tt.cmd)(tt.update))
		})
	}
}

func TestTimezoneCommand(t *testing.T) {
	t.Parallel()

	const privateID = 12
	prefs := &fakeTimezonePreferences{zones: map[int64]string{}}
	command := testTimezoneBot(t, prefs, nil)
	privateCommand := func(text string) string { return command(privateID, models.ChatTypePrivate, text).text }

	must.StrContains(t, privateCommand("/timezone"), "/timezone Area/City")
	must.StrContains(t, privateCommand("/timezone@f1bot Europe/Moscow"), "Europe/Moscow")
	must.Eq(t, "Europe/Moscow", prefs.zones[privateID])
	must.StrContains(t, privateCommand("/timezone America/New_York"), "America/New_York")
	must.Eq(t, "America/New_York", prefs.zones[privateID])
	for _, text := range []string{"/timezone Mars/Olympus", "/timezone Local"} {
		must.StrContains(t, privateCommand(text), "Unknown time zone")
		must.Eq(t, "America/New_York", prefs.zones[privateID])
	}
	must.StrContains(t, privateCommand("/timezone UTC extra"), "/timezone Area/City")
	must.Eq(t, "America/New_York", prefs.zones[privateID])

	for _, kind := range []models.ChatType{models.ChatTypeGroup, models.ChatTypeSupergroup, models.ChatTypeChannel} {
		must.StrContains(t, command(-100, kind, "/timezone UTC").text, "private chat")
		must.StrContains(t, command(-100, kind, "/timezone reset").text, "private chat")
		must.Eq(t, map[int64]string{privateID: "America/New_York"}, prefs.zones)
	}

	must.StrContains(t, privateCommand("/timezone UTC"), "UTC")
	must.Eq(t, "UTC", prefs.zones[privateID])
	must.StrContains(t, privateCommand("/timezone reset"), "bot default")
	must.Eq(t, map[int64]string{}, prefs.zones)
	// Group and channel commands never call either mutation on the preference store.
	must.Eq(t, 3, prefs.sets)
	must.Eq(t, 1, prefs.resets)
}

func TestNextRaceUsesPrivateTimezoneAndKeepsTheCachedSchedule(t *testing.T) {
	t.Parallel()

	rome, err := time.LoadLocation("Europe/Rome")
	must.NoError(t, err)
	startsAt := time.Date(2026, time.March, 29, 1, 5, 0, 0, time.UTC).In(rome)
	week := &f1calendar.RaceWeek{Location: "Monza", Sessions: []f1calendar.SessionToBeDone{{Name: "gp", Time: startsAt}}}
	prefs := &fakeTimezonePreferences{zones: map[int64]string{
		1: "America/New_York", 2: "Asia/Tokyo", 4: "not/a-zone", -100: "UTC",
	}}
	command := testTimezoneBot(t, prefs, fixedRaceWeek{week: week})

	for _, tc := range []struct {
		id       int64
		kind     models.ChatType
		zone     string
		wantTime string
	}{
		{1, models.ChatTypePrivate, "America/New_York", "Sat 28 Mar 21:05"},
		{2, models.ChatTypePrivate, "Asia/Tokyo", "Sun 29 Mar 10:05"},
		{3, models.ChatTypePrivate, "Europe/Rome", "Sun 29 Mar 03:05"},
		{4, models.ChatTypePrivate, "Europe/Rome", "Sun 29 Mar 03:05"},
		{-100, models.ChatTypeGroup, "Europe/Rome", "Sun 29 Mar 03:05"},
		{-100, models.ChatTypeChannel, "Europe/Rome", "Sun 29 Mar 03:05"},
	} {
		reply := command(tc.id, tc.kind, "/nextrace")
		must.StrContains(t, reply.text, tc.zone)
		must.StrContains(t, reply.text, tc.wantTime)
		must.Eq(t, models.ParseModeHTML, reply.mode)
	}
	command(1, models.ChatTypePrivate, "/timezone reset")
	must.StrContains(t, command(1, models.ChatTypePrivate, "/nextrace").text, "Sun 29 Mar 03:05")
	must.Eq(t, []int64{1, 2, 3, 4, 1}, prefs.lookups)
	must.True(t, week.Sessions[0].Time.Equal(startsAt))
}

type fakeTimezonePreferences struct {
	zones   map[int64]string
	lookups []int64
	sets    int
	resets  int
}

func (p *fakeTimezonePreferences) GetTimezone(_ context.Context, id int64) (string, error) {
	p.lookups = append(p.lookups, id)
	return p.zones[id], nil
}

func (p *fakeTimezonePreferences) SetTimezone(_ context.Context, id int64, zone string) error {
	p.sets++
	p.zones[id] = zone
	return nil
}

func (p *fakeTimezonePreferences) ResetTimezone(_ context.Context, id int64) error {
	p.resets++
	delete(p.zones, id)
	return nil
}

type fixedRaceWeek struct{ week *f1calendar.RaceWeek }

func (r fixedRaceWeek) GetRaceWeek(context.Context) (*f1calendar.RaceWeek, error) { return r.week, nil }

type telegramTestClient func(*http.Request) (*http.Response, error)

func (f telegramTestClient) Do(req *http.Request) (*http.Response, error) { return f(req) }

type timezoneTestReply struct {
	chatID string
	text   string
	mode   models.ParseMode
}

func testTimezoneBot(t *testing.T, prefs TimezonePreferences, repo f1calendar.RaceWeekRepository) func(int64, models.ChatType, string) timezoneTestReply {
	t.Helper()

	var replies []timezoneTestReply
	client := telegramTestClient(func(req *http.Request) (*http.Response, error) {
		req.Body = http.MaxBytesReader(nil, req.Body, 1<<20)
		defer func() { _ = req.Body.Close() }()
		must.Eq(t, "/botfake-token/sendMessage", req.URL.Path)
		err := req.ParseMultipartForm(1 << 20) // #nosec G120 -- the mock request body has an explicit size limit.
		must.NoError(t, err)
		replies = append(replies, timezoneTestReply{
			chatID: req.PostForm.Get("chat_id"),
			text:   req.PostForm.Get("text"),
			mode:   models.ParseMode(req.PostForm.Get("parse_mode")),
		})
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{}}`))}, nil
	})
	b, err := bot.New("fake-token", bot.WithSkipGetMe(), bot.WithNotAsyncHandlers(), bot.WithHTTPClient(time.Second, client))
	must.NoError(t, err)
	NewTelegramBotHandlers(nil, prefs, repo).RegisterHandlers(b)

	return func(id int64, kind models.ChatType, text string) timezoneTestReply {
		msg := &models.Message{Chat: models.Chat{ID: id, Type: kind}, Text: text}
		update := &models.Update{Message: msg}
		if kind == models.ChatTypeChannel {
			update = &models.Update{ChannelPost: msg}
		}
		before := len(replies)
		b.ProcessUpdate(t.Context(), update)
		must.Eq(t, before+1, len(replies))
		must.Eq(t, strconv.FormatInt(id, 10), replies[before].chatID)
		return replies[before]
	}
}
