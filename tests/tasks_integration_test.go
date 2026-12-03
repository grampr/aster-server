package tests

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	protocolgo "github.com/grampr/Aster-protocol/packages/protocol-go/generated"
	"github.com/grampr/aster-server/internal/auth"
	"github.com/grampr/aster-server/internal/chat"
	"github.com/grampr/aster-server/internal/httpapi"
	postgresplatform "github.com/grampr/aster-server/internal/platform/postgres"
	"github.com/grampr/aster-server/migrations"
)

type channelTaskResponse struct {
	ID        uuid.UUID `json:"id"`
	ChannelID uuid.UUID `json:"channel_id"`
	CreatedBy uuid.UUID `json:"created_by"`
	Title     string    `json:"title"`
	StartDate string    `json:"start_date"`
	EndDate   string    `json:"end_date"`
	Status    string    `json:"status"`
	CanEdit   bool      `json:"can_edit"`
}

type channelTaskListResponse struct {
	Tasks     []channelTaskResponse `json:"tasks"`
	CanCreate bool                  `json:"can_create"`
}

func TestChannelTasks(t *testing.T) {
	databaseURL := os.Getenv("ASTER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("ASTER_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := postgresplatform.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := postgresplatform.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE guilds, users CASCADE`); err != nil {
		t.Fatal(err)
	}

	hasher, err := auth.NewPasswordHasher(auth.PasswordParams{Memory: 64, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32})
	if err != nil {
		t.Fatal(err)
	}
	authService, err := auth.NewService(auth.NewPostgresStore(pool), hasher, 15*time.Minute, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	chatService, err := chat.NewService(chat.NewPostgresStore(pool))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(httpapi.New(authService, chatService, nil, logger, "test"))
	defer server.Close()
	client := server.Client()
	base := server.URL + "/api/v1"

	owner := registerTestUser(t, server, "owner@example.com", "Owner").AccessToken
	member := registerTestUser(t, server, "member@example.com", "Member").AccessToken
	manager := registerTestUser(t, server, "manager@example.com", "Manager").AccessToken
	outsider := registerTestUser(t, server, "outsider@example.com", "Outsider").AccessToken
	memberUser := requestJSON[protocolgo.UserSelf](t, client, http.MethodGet, base+"/users/@me", nil, member, http.StatusOK)
	managerUser := requestJSON[protocolgo.UserSelf](t, client, http.MethodGet, base+"/users/@me", nil, manager, http.StatusOK)

	guild := requestJSON[protocolgo.Guild](t, client, http.MethodPost, base+"/guilds", protocolgo.CreateGuildRequest{Name: "Planning"}, owner, http.StatusCreated)
	guildPath := base + "/guilds/" + guild.Id.String()
	invite := requestJSON[protocolgo.Invite](t, client, http.MethodPost, guildPath+"/invites", map[string]any{}, owner, http.StatusCreated)
	for _, token := range []string{member, manager} {
		requestJSON[protocolgo.GuildMember](t, client, http.MethodPost, base+"/invites/"+invite.Code+"/accept", nil, token, http.StatusOK)
	}
	newChannel := func(name, kind string) (string, uuid.UUID) {
		t.Helper()
		channel := requestJSON[protocolgo.Channel](t, client, http.MethodPost, guildPath+"/channels", map[string]string{"name": name, "type": kind}, owner, http.StatusCreated)
		return base + "/channels/" + channel.Id.String() + "/tasks", channel.Id
	}
	plan, channelID := newChannel("Roadmap", "TEXT")
	other, _ := newChannel("Other", "TEXT")
	voice, _ := newChannel("Voice", "VOICE")
	requestJSON[protocolgo.Error](t, client, http.MethodGet, plan, nil, "", http.StatusUnauthorized)
	requestJSON[protocolgo.Error](t, client, http.MethodGet, plan, nil, outsider, http.StatusNotFound)
	requestJSON[protocolgo.Error](t, client, http.MethodGet, voice, nil, owner, http.StatusNotFound)
	empty := requestJSON[channelTaskListResponse](t, client, http.MethodGet, plan, nil, member, http.StatusOK)
	if empty.Tasks == nil || len(empty.Tasks) != 0 || !empty.CanCreate {
		t.Fatalf("unexpected empty task list: %+v", empty)
	}

	valid := map[string]any{"title": "  冬の予定  ", "start_date": "2026-12-05", "end_date": "2026-12-05", "status": "TODO"}
	for _, invalid := range []map[string]any{
		{},
		{"title": "bad", "start_date": "2026-02-29", "end_date": "2026-12-05", "status": "TODO"},
		{"title": "bad", "start_date": "2026-12-06", "end_date": "2026-12-05", "status": "TODO"},
		{"title": "bad", "start_date": "2026-12-05", "end_date": "2026-12-05", "status": "OTHER"},
	} {
		requestJSON[protocolgo.Error](t, client, http.MethodPost, plan, invalid, member, http.StatusBadRequest)
	}
	created := requestJSON[channelTaskResponse](t, client, http.MethodPost, plan, valid, member, http.StatusCreated)
	if created.ID == uuid.Nil || created.CreatedBy != memberUser.Id || created.ChannelID != channelID || created.Title != "冬の予定" || created.StartDate != "2026-12-05" || created.EndDate != created.StartDate || created.Status != "TODO" || !created.CanEdit {
		t.Fatalf("unexpected created task: %+v", created)
	}
	task := plan + "/" + created.ID.String()
	wrong := other + "/" + created.ID.String()
	requestJSON[protocolgo.Error](t, client, http.MethodPatch, wrong, map[string]any{"status": "DONE"}, owner, http.StatusNotFound)
	requestJSON[protocolgo.Error](t, client, http.MethodDelete, wrong, nil, owner, http.StatusNotFound)
	requestJSON[protocolgo.Error](t, client, http.MethodPatch, task, map[string]any{"status": "DONE"}, manager, http.StatusForbidden)
	requestJSON[protocolgo.Error](t, client, http.MethodDelete, task, nil, manager, http.StatusForbidden)
	for _, invalid := range []map[string]any{
		{},
		{"title": nil},
		{"title": strings.Repeat("界", 121)},
		{"end_date": "2026-12-04"},
		{"start_date": "2026-12-06"},
		{"status": 123},
		{"created_by": managerUser.Id},
	} {
		requestJSON[protocolgo.Error](t, client, http.MethodPatch, task, invalid, member, http.StatusBadRequest)
	}
	changed := requestJSON[channelTaskResponse](t, client, http.MethodPatch, task, map[string]any{"status": "IN_PROGRESS"}, member, http.StatusOK)
	if changed.ID != created.ID || changed.CreatedBy != created.CreatedBy || changed.Title != created.Title || changed.StartDate != created.StartDate || changed.EndDate != created.EndDate || changed.Status != "IN_PROGRESS" || !changed.CanEdit {
		t.Fatalf("patch should retain unspecified and immutable fields: %+v", changed)
	}
	asManager := requestJSON[channelTaskListResponse](t, client, http.MethodGet, plan, nil, manager, http.StatusOK)
	if len(asManager.Tasks) != 1 || asManager.Tasks[0].CanEdit || !asManager.CanCreate {
		t.Fatalf("unexpected permissions before role assignment: %+v", asManager)
	}
	asOwner := requestJSON[channelTaskListResponse](t, client, http.MethodGet, plan, nil, owner, http.StatusOK)
	if len(asOwner.Tasks) != 1 || !asOwner.Tasks[0].CanEdit || !asOwner.CanCreate {
		t.Fatalf("unexpected owner capabilities: %+v", asOwner)
	}
	otherList := requestJSON[channelTaskListResponse](t, client, http.MethodGet, other, nil, owner, http.StatusOK)
	if len(otherList.Tasks) != 0 {
		t.Fatalf("task leaked to another channel: %+v", otherList)
	}

	role := requestJSON[protocolgo.Role](t, client, http.MethodPost, guildPath+"/roles", map[string]any{"name": "Managers", "permissions": chat.PermViewChannel | chat.PermManageChannels}, owner, http.StatusCreated)
	requestJSON[protocolgo.GuildMember](t, client, http.MethodPatch, guildPath+"/members/"+managerUser.Id.String(), map[string]any{"role_ids": []uuid.UUID{role.Id}}, owner, http.StatusOK)
	if _, err := pool.Exec(ctx, `UPDATE guild_roles SET permissions = $2 WHERE guild_id = $1 AND is_default`, guild.Id, chat.PermViewChannel); err != nil {
		t.Fatal(err)
	}
	readonly := requestJSON[channelTaskListResponse](t, client, http.MethodGet, plan, nil, member, http.StatusOK)
	if len(readonly.Tasks) != 1 || readonly.Tasks[0].CanEdit || readonly.CanCreate {
		t.Fatalf("unexpected read-only capabilities: %+v", readonly)
	}
	requestJSON[protocolgo.Error](t, client, http.MethodPost, plan, valid, member, http.StatusForbidden)
	requestJSON[protocolgo.Error](t, client, http.MethodPatch, task, map[string]any{"status": "DONE"}, member, http.StatusForbidden)
	requestJSON[protocolgo.Error](t, client, http.MethodDelete, task, nil, member, http.StatusForbidden)
	asManager = requestJSON[channelTaskListResponse](t, client, http.MethodGet, plan, nil, manager, http.StatusOK)
	if len(asManager.Tasks) != 1 || !asManager.Tasks[0].CanEdit || asManager.CanCreate {
		t.Fatalf("unexpected manager capabilities: %+v", asManager)
	}
	requestJSON[protocolgo.Error](t, client, http.MethodPost, plan, valid, manager, http.StatusForbidden)
	requestJSON[channelTaskResponse](t, client, http.MethodPatch, task, map[string]any{"status": "DONE"}, manager, http.StatusOK)
	if _, err := pool.Exec(ctx, `UPDATE guild_roles SET permissions = 0 WHERE guild_id = $1 AND is_default`, guild.Id); err != nil {
		t.Fatal(err)
	}
	requestJSON[protocolgo.Error](t, client, http.MethodGet, plan, nil, member, http.StatusNotFound)
	requestJSON[struct{}](t, client, http.MethodDelete, task, nil, manager, http.StatusNoContent)
	requestJSON[protocolgo.Error](t, client, http.MethodDelete, task, nil, manager, http.StatusNotFound)

	requestJSON[channelTaskResponse](t, client, http.MethodPost, plan, valid, owner, http.StatusCreated)
	requestJSON[struct{}](t, client, http.MethodDelete, base+"/channels/"+channelID.String(), nil, owner, http.StatusNoContent)
	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM channel_tasks WHERE channel_id = $1`, channelID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("channel tasks were not cleaned up: remaining=%d err=%v", remaining, err)
	}
}
