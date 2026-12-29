package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/shoenig/test/must"
)

type commandsHTTPClient func(*http.Request) (*http.Response, error)

func (f commandsHTTPClient) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSetCommands(t *testing.T) {
	t.Parallel()

	requests := make(map[string][]string)
	client := commandsHTTPClient(func(req *http.Request) (*http.Response, error) {
		req.Body = http.MaxBytesReader(nil, req.Body, 1<<20)
		defer func() { _ = req.Body.Close() }()
		must.Eq(t, http.MethodPost, req.Method)
		must.Eq(t, "/botfake-token/setMyCommands", req.URL.Path)
		err := req.ParseMultipartForm(1 << 20) // #nosec G120 -- the mock request body has an explicit size limit.
		must.NoError(t, err)

		scope := struct {
			Type string `json:"type"`
		}{Type: "default"}
		if rawScope := req.PostForm.Get("scope"); rawScope != "" {
			must.NoError(t, json.Unmarshal([]byte(rawScope), &scope))
		}
		_, exists := requests[scope.Type]
		must.False(t, exists)

		var commands []models.BotCommand
		must.NoError(t, json.Unmarshal([]byte(req.PostForm.Get("commands")), &commands))
		names := make([]string, 0, len(commands))
		for _, command := range commands {
			names = append(names, command.Command)
		}
		requests[scope.Type] = names

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`)),
		}, nil
	})
	b, err := bot.New("fake-token", bot.WithSkipGetMe(), bot.WithHTTPClient(time.Second, client))
	must.NoError(t, err)
	must.NoError(t, setCommands(t.Context(), b))

	must.Eq(t, map[string][]string{
		"default":           {"subscribe", "unsubscribe", "nextrace"},
		"all_private_chats": {"subscribe", "unsubscribe", "nextrace", "timezone"},
	}, requests)
}
