package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	protocolgo "github.com/grampr/Aster-protocol/packages/protocol-go/generated"
	"github.com/grampr/aster-server/internal/auth"
	"github.com/grampr/aster-server/internal/chat"
	"github.com/grampr/aster-server/internal/gateway"
	"github.com/grampr/aster-server/internal/voice"
)

const maxRequestBodyBytes = 64 << 10

type Server struct {
	auth           *auth.Service
	chat           *chat.Service
	gateway        *gateway.Service
	voice          *voice.Service
	corsOrigins    map[string]struct{}
	logger         *slog.Logger
	version        string
	requestLimiter *fixedWindowLimiter
	loginLimiter   *fixedWindowLimiter
	mailLimiter    *fixedWindowLimiter
}

func New(authService *auth.Service, chatService *chat.Service, gatewayService *gateway.Service, logger *slog.Logger, version string, options ...Option) http.Handler {
	server := &Server{
		auth: authService, chat: chatService, gateway: gatewayService, logger: logger, version: version,
		requestLimiter: newFixedWindowLimiter(60, time.Minute),
		loginLimiter:   newFixedWindowLimiter(5, 15*time.Minute),
		mailLimiter:    newFixedWindowLimiter(5, time.Hour),
	}
	for _, option := range options {
		option(server)
	}
	if server.voice != nil {
		server.voice.SetNotifier(server.publishVoiceState)
	}
	if gatewayService != nil {
		gatewayService.SetOnUserGone(server.userGone)
	}
	mux := http.NewServeMux()
	if gatewayService != nil {
		mux.Handle("GET /gateway/v1", gatewayService)
	}
	mux.HandleFunc("GET /api/v1/health", server.health)
	mux.HandleFunc("POST /api/v1/auth/password/register", server.register)
	mux.HandleFunc("POST /api/v1/auth/password/login", server.login)
	mux.HandleFunc("POST /api/v1/auth/google/authorize", server.beginGoogleLogin)
	mux.HandleFunc("GET /api/v1/auth/google/callback", server.completeGoogleLogin)
	mux.HandleFunc("POST /api/v1/auth/google/exchange", server.exchangeGoogleLogin)
	mux.HandleFunc("POST /api/v1/auth/google/link", server.linkGoogleIdentity)
	mux.HandleFunc("POST /api/v1/auth/email/verification", server.requestEmailVerification)
	mux.HandleFunc("POST /api/v1/auth/email/verify", server.verifyEmail)
	mux.HandleFunc("POST /api/v1/auth/password/reset-request", server.requestPasswordReset)
	mux.HandleFunc("POST /api/v1/auth/password/reset", server.resetPassword)
	mux.HandleFunc("DELETE /api/v1/users/@me/authentication-methods/{method}", server.unlinkAuthenticationMethod)
	mux.HandleFunc("POST /api/v1/auth/token/refresh", server.refresh)
	mux.HandleFunc("POST /api/v1/auth/logout", server.logout)
	mux.HandleFunc("GET /api/v1/users/@me", server.currentUser)
	mux.HandleFunc("PUT /api/v1/users/@me/presence", server.updatePresence)
	mux.HandleFunc("GET /api/v1/guilds", server.listGuilds)
	mux.HandleFunc("POST /api/v1/guilds", server.createGuild)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}", server.getGuild)
	mux.HandleFunc("PATCH /api/v1/guilds/{guild_id}", server.updateGuild)
	mux.HandleFunc("DELETE /api/v1/guilds/{guild_id}", server.deleteGuild)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}/channels", server.listChannels)
	mux.HandleFunc("POST /api/v1/guilds/{guild_id}/channels", server.createChannel)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}/members", server.listMembers)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}/members/{user_id}", server.getMember)
	mux.HandleFunc("PATCH /api/v1/guilds/{guild_id}/members/{user_id}", server.updateMember)
	mux.HandleFunc("DELETE /api/v1/guilds/{guild_id}/members/{user_id}", server.removeMember)
	mux.HandleFunc("DELETE /api/v1/guilds/{guild_id}/members/@me", server.leaveGuild)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}/roles", server.listRoles)
	mux.HandleFunc("POST /api/v1/guilds/{guild_id}/roles", server.createRole)
	mux.HandleFunc("PATCH /api/v1/guilds/{guild_id}/roles/{role_id}", server.updateRole)
	mux.HandleFunc("DELETE /api/v1/guilds/{guild_id}/roles/{role_id}", server.deleteRole)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}/invites", server.listInvites)
	mux.HandleFunc("POST /api/v1/guilds/{guild_id}/invites", server.createInvite)
	mux.HandleFunc("DELETE /api/v1/guilds/{guild_id}/invites/{invite_id}", server.deleteInvite)
	mux.HandleFunc("GET /api/v1/invites/{invite_code}", server.getInvite)
	mux.HandleFunc("POST /api/v1/invites/{invite_code}/accept", server.acceptInvite)
	mux.HandleFunc("GET /api/v1/channels/{channel_id}", server.getChannel)
	mux.HandleFunc("PATCH /api/v1/channels/{channel_id}", server.updateChannel)
	mux.HandleFunc("GET /api/v1/channels/{channel_id}/tasks", server.listChannelTasks)
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/tasks", server.createChannelTask)
	mux.HandleFunc("PATCH /api/v1/channels/{channel_id}/tasks/{task_id}", server.updateChannelTask)
	mux.HandleFunc("DELETE /api/v1/channels/{channel_id}/tasks/{task_id}", server.deleteChannelTask)
	mux.HandleFunc("GET /api/v1/channels/{channel_id}/threads", server.listThreads)
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/threads", server.createThread)
	mux.HandleFunc("GET /api/v1/channels/{channel_id}/voice", server.voiceRoute(server.listVoiceStates))
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/voice", server.voiceRoute(server.joinVoiceChannel))
	mux.HandleFunc("PATCH /api/v1/voice/sessions/@me", server.voiceRoute(server.updateVoiceState))
	mux.HandleFunc("DELETE /api/v1/voice/sessions/@me", server.voiceRoute(server.leaveVoiceChannel))
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/attachments/intents", server.createAttachmentIntent)
	mux.HandleFunc("GET /api/v1/attachments/{attachment_id}", server.getAttachment)
	mux.HandleFunc("DELETE /api/v1/attachments/{attachment_id}", server.deleteAttachment)
	mux.HandleFunc("POST /api/v1/attachments/{attachment_id}/finalize", server.finalizeAttachment)
	mux.HandleFunc("GET /api/v1/attachments/{attachment_id}/content", server.downloadAttachment)
	mux.HandleFunc("POST /api/v1/attachments/{attachment_id}/download-intents", server.createAttachmentDownloadIntent)
	mux.HandleFunc("PUT /api/v1/channels/{channel_id}/read-state", server.updateReadState)
	mux.HandleFunc("GET /api/v1/users/@me/read-states", server.listReadStates)
	mux.HandleFunc("GET /api/v1/guilds/{guild_id}/messages/search", server.searchMessages)
	mux.HandleFunc("GET /api/v1/users/@me/channels", server.listDirectChannels)
	mux.HandleFunc("POST /api/v1/users/@me/channels", server.openDirectChannel)
	mux.HandleFunc("DELETE /api/v1/channels/{channel_id}", server.deleteChannel)
	mux.HandleFunc("GET /api/v1/channels/{channel_id}/messages", server.listMessages)
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/messages", server.createMessage)
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/typing", server.startTyping)
	mux.HandleFunc("GET /api/v1/channels/{channel_id}/messages/{message_id}", server.getMessage)
	mux.HandleFunc("PATCH /api/v1/channels/{channel_id}/messages/{message_id}", server.updateMessage)
	mux.HandleFunc("DELETE /api/v1/channels/{channel_id}/messages/{message_id}", server.deleteMessage)
	mux.HandleFunc("PUT /api/v1/channels/{channel_id}/messages/{message_id}/reactions/{emoji}", server.addMessageReaction)
	mux.HandleFunc("DELETE /api/v1/channels/{channel_id}/messages/{message_id}/reactions/{emoji}", server.removeMessageReaction)
	return server.cors(server.requestID(server.recoverPanic(mux)))
}

func (s *Server) health(writer http.ResponseWriter, request *http.Request) {
	writeJSON(writer, http.StatusOK, protocolgo.HealthResponse{
		Status: protocolgo.Ok, Version: s.version, Time: time.Now().UTC(),
	})
}

func (s *Server) register(writer http.ResponseWriter, request *http.Request) {
	if !s.allowRequest(writer, request, "auth_register") {
		return
	}
	var body protocolgo.RegisterPasswordRequest
	if err := decodeJSON(writer, request, &body); err != nil {
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_REQUEST", "Request body is invalid", err)
		return
	}
	tokens, err := s.auth.Register(request.Context(), auth.RegisterInput{
		Email: string(body.Email), Password: string(body.Password), DisplayName: body.DisplayName,
	})
	if err != nil {
		s.handleAuthError(writer, request, err)
		return
	}
	s.audit(request, "password_register", "succeeded", "session_id", tokens.SessionID)
	writeJSON(writer, http.StatusCreated, tokenResponse(tokens))
}

func (s *Server) login(writer http.ResponseWriter, request *http.Request) {
	if !s.allowRequest(writer, request, "auth_login") {
		return
	}
	var body protocolgo.LoginPasswordRequest
	if err := decodeJSON(writer, request, &body); err != nil {
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_REQUEST", "Request body is invalid", err)
		return
	}
	loginKey := clientIP(request) + "|" + strings.ToLower(strings.TrimSpace(string(body.Email)))
	result := s.loginLimiter.Take(loginKey)
	if !result.Allowed {
		s.writeRateLimited(writer, request, "auth_login_failure", result)
		return
	}
	tokens, err := s.auth.Login(request.Context(), auth.LoginInput{Email: string(body.Email), Password: string(body.Password)})
	if err != nil {
		s.handleAuthError(writer, request, err)
		return
	}
	s.loginLimiter.Reset(loginKey)
	s.audit(request, "password_login", "succeeded", "session_id", tokens.SessionID)
	writeJSON(writer, http.StatusOK, tokenResponse(tokens))
}

func (s *Server) refresh(writer http.ResponseWriter, request *http.Request) {
	if !s.allowRequest(writer, request, "auth_refresh") {
		return
	}
	var body protocolgo.RefreshSessionRequest
	if err := decodeJSON(writer, request, &body); err != nil {
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_REQUEST", "Request body is invalid", err)
		return
	}
	tokens, err := s.auth.Refresh(request.Context(), string(body.RefreshToken))
	if err != nil {
		s.handleAuthError(writer, request, err)
		return
	}
	s.audit(request, "session_refresh", "succeeded", "session_id", tokens.SessionID)
	writeJSON(writer, http.StatusOK, tokenResponse(tokens))
}

func (s *Server) logout(writer http.ResponseWriter, request *http.Request) {
	if !s.allowRequest(writer, request, "auth_logout") {
		return
	}
	accessToken, err := bearerToken(request)
	if err != nil {
		s.writeError(writer, request, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication is required", nil)
		return
	}
	var body protocolgo.LogoutRequest
	if err := decodeJSON(writer, request, &body); err != nil {
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_REQUEST", "Request body is invalid", err)
		return
	}
	if err := s.auth.Logout(request.Context(), accessToken, string(body.RefreshToken)); err != nil {
		s.handleAuthError(writer, request, err)
		return
	}
	s.audit(request, "session_logout", "succeeded")
	writer.WriteHeader(http.StatusNoContent)
}

func (s *Server) currentUser(writer http.ResponseWriter, request *http.Request) {
	if !s.allowRequest(writer, request, "users_me") {
		return
	}
	accessToken, err := bearerToken(request)
	if err != nil {
		s.writeError(writer, request, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication is required", nil)
		return
	}
	user, err := s.auth.Authenticate(request.Context(), accessToken)
	if err != nil {
		s.handleAuthError(writer, request, err)
		return
	}
	response, err := userSelfResponse(user)
	if err != nil {
		s.writeError(writer, request, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", err)
		return
	}
	writeJSON(writer, http.StatusOK, response)
}

func userSelfResponse(user auth.User) (protocolgo.UserSelf, error) {
	methods := make([]protocolgo.AuthenticationMethod, 0, len(user.AuthenticationMethods))
	for _, method := range user.AuthenticationMethods {
		value := protocolgo.AuthenticationMethod(method)
		if !value.Valid() {
			return protocolgo.UserSelf{}, fmt.Errorf("unsupported authentication method %q", method)
		}
		methods = append(methods, value)
	}
	return protocolgo.UserSelf{
		Id: user.ID, Email: protocolgo.Email(user.Email), EmailVerified: user.EmailVerified,
		DisplayName: user.DisplayName, AvatarUrl: user.AvatarURL,
		AuthenticationMethods: methods, CreatedAt: user.CreatedAt,
	}, nil
}

func (s *Server) allowRequest(writer http.ResponseWriter, request *http.Request, bucket string) bool {
	result := s.requestLimiter.Take(clientIP(request) + "|" + bucket)
	setRateLimitHeaders(writer.Header(), bucket, result)
	if !result.Allowed {
		s.writeRateLimited(writer, request, bucket, result)
		return false
	}
	return true
}

func (s *Server) handleAuthError(writer http.ResponseWriter, request *http.Request, err error) {
	var validationError *auth.ValidationError
	switch {
	case errors.As(err, &validationError):
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_REQUEST", validationError.Error(), nil)
	case errors.Is(err, auth.ErrEmailAlreadyRegistered):
		s.writeError(writer, request, http.StatusConflict, "EMAIL_ALREADY_REGISTERED", "Email is already registered", nil)
	case errors.Is(err, auth.ErrInvalidCredentials):
		s.writeError(writer, request, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Email or password is incorrect", nil)
	case errors.Is(err, auth.ErrInvalidRefreshToken):
		s.writeError(writer, request, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "Refresh token is invalid or expired", nil)
	case errors.Is(err, auth.ErrInvalidAuthorizationGrant):
		s.writeError(writer, request, http.StatusBadRequest, "INVALID_AUTHORIZATION_GRANT", "Authorization grant is invalid or expired", nil)
	case errors.Is(err, auth.ErrAccountLinkRequired):
		s.writeError(writer, request, http.StatusConflict, "ACCOUNT_LINK_REQUIRED", "Sign in to the existing account before linking Google", nil)
	case errors.Is(err, auth.ErrMailUnavailable):
		s.writeError(writer, request, http.StatusServiceUnavailable, "MAIL_UNAVAILABLE", "Email delivery is not available", nil)
	case errors.Is(err, auth.ErrIdentityAlreadyLinked):
		s.writeError(writer, request, http.StatusConflict, "IDENTITY_ALREADY_LINKED", "This Google identity is already linked to an account", nil)
	case errors.Is(err, auth.ErrLastAuthenticationMethod):
		s.writeError(writer, request, http.StatusConflict, "LAST_AUTHENTICATION_METHOD", "The last authentication method cannot be unlinked", nil)
	case errors.Is(err, auth.ErrAuthMethodNotLinked):
		s.writeError(writer, request, http.StatusNotFound, "NOT_FOUND", "Resource not found", nil)
	case errors.Is(err, auth.ErrGoogleUnavailable):
		s.writeError(writer, request, http.StatusServiceUnavailable, "GOOGLE_UNAVAILABLE", "Google login is not available", nil)
	case errors.Is(err, auth.ErrUnauthorized):
		s.writeError(writer, request, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication is required", nil)
	default:
		s.writeError(writer, request, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", err)
	}
}

func (s *Server) writeError(writer http.ResponseWriter, request *http.Request, status int, code, message string, cause error) {
	requestID := requestIDFromContext(request)
	if cause != nil {
		s.logger.Error("request failed", "request_id", requestID, "method", request.Method, "path", request.URL.Path, "error", cause)
	}
	if status == http.StatusUnauthorized || (status == http.StatusConflict && (code == "EMAIL_ALREADY_REGISTERED" || code == "ACCOUNT_LINK_REQUIRED" || code == "IDENTITY_ALREADY_LINKED")) || status == http.StatusTooManyRequests {
		s.audit(request, "authentication", "rejected", "code", code)
	}
	if status == http.StatusUnauthorized {
		writer.Header().Set("WWW-Authenticate", "Bearer")
	}
	id, _ := uuid.Parse(requestID)
	writeJSON(writer, status, protocolgo.Error{Code: code, Message: message, RequestId: id})
}

func (s *Server) audit(request *http.Request, event, outcome string, attributes ...any) {
	base := []any{
		"event", event,
		"outcome", outcome,
		"request_id", requestIDFromContext(request),
		"client_ip", clientIP(request),
	}
	s.logger.Info("authentication audit", append(base, attributes...)...)
}

func (s *Server) writeRateLimited(writer http.ResponseWriter, request *http.Request, bucket string, result limitResult) {
	setRateLimitHeaders(writer.Header(), bucket, result)
	retrySeconds := int64(result.RetryAfter.Round(time.Second) / time.Second)
	if retrySeconds < 1 {
		retrySeconds = 1
	}
	writer.Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
	details := map[string]any{"retry_after_ms": result.RetryAfter.Milliseconds()}
	id, _ := uuid.Parse(requestIDFromContext(request))
	writeJSON(writer, http.StatusTooManyRequests, protocolgo.Error{
		Code: "RATE_LIMITED", Message: "Too many requests", RequestId: id, Details: &details,
	})
}

func tokenResponse(tokens auth.SessionTokens) protocolgo.SessionTokenResponse {
	return protocolgo.SessionTokenResponse{
		AccessToken: tokens.AccessToken, RefreshToken: tokens.RefreshToken,
		TokenType: protocolgo.Bearer, SessionId: tokens.SessionID,
		ExpiresIn:        int(tokens.AccessExpiresIn / time.Second),
		RefreshExpiresIn: int(tokens.RefreshExpiresIn / time.Second),
	}
}

func decodeJSON(writer http.ResponseWriter, request *http.Request, target any) error {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("Content-Type must be application/json")
	}
	request.Body = http.MaxBytesReader(writer, request.Body, maxRequestBodyBytes)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func writeJSON(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(body)
}

func bearerToken(request *http.Request) (string, error) {
	parts := strings.Fields(request.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", auth.ErrUnauthorized
	}
	return parts[1], nil
}

func clientIP(request *http.Request) string {
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err == nil {
		return host
	}
	return request.RemoteAddr
}

func setRateLimitHeaders(header http.Header, bucket string, result limitResult) {
	header.Set("X-RateLimit-Limit", strconv.Itoa(result.Limit))
	header.Set("X-RateLimit-Remaining", strconv.Itoa(result.Remaining))
	header.Set("X-RateLimit-Reset", strconv.FormatInt(result.Reset.Unix(), 10))
	header.Set("X-RateLimit-Bucket", bucket)
}
