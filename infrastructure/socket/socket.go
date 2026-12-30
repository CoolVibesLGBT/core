package socket

import (
	"context"
	"core/application/ports"
	"core/constants"
	domainuser "core/domain/user"
	"core/infrastructure/auth"
	"core/infrastructure/socket/managers"
	userModel "core/models"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/stdr"
	"github.com/google/uuid"
	"github.com/rs/cors"
	socketio "github.com/vchitai/go-socket.io/v4"
	"github.com/vchitai/go-socket.io/v4/engineio"
	"github.com/vchitai/go-socket.io/v4/engineio/transport"
	"github.com/vchitai/go-socket.io/v4/engineio/transport/polling"
	"github.com/vchitai/go-socket.io/v4/engineio/transport/websocket"
	socketlogger "github.com/vchitai/go-socket.io/v4/logger"
	"gorm.io/gorm"
)

var Server *socketio.Server
var userConnections = make(map[string]socketio.Conn)
var userPublicIDs = make(map[string]int64) // map[socketID]publicID
var socketSessions = make(map[string]string)
var serverMu sync.RWMutex
var connectionsMu sync.RWMutex
var allowOriginFunc = func(r *http.Request) bool {
	return true
}

var errSocketUserNotFound = errors.New("socket session user not found")

type socketAuthAcknowledgement struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type Runtime struct {
	socketServer        *socketio.Server
	httpServer          *http.Server
	listener            net.Listener
	errors              chan error
	done                chan struct{}
	wg                  sync.WaitGroup
	shutdownOnce        sync.Once
	shutdownErr         error
	hijackedMu          sync.Mutex
	hijackedConnections map[net.Conn]struct{}
}

func (r *Runtime) SocketServer() *socketio.Server {
	if r == nil {
		return nil
	}
	return r.socketServer
}

func (r *Runtime) Addr() net.Addr {
	if r == nil || r.listener == nil {
		return nil
	}
	return r.listener.Addr()
}

func (r *Runtime) Errors() <-chan error {
	if r == nil {
		return nil
	}
	return r.errors
}

func (r *Runtime) Done() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.done
}

type socketLogFilter struct {
	inner logr.LogSink
}

func (s *socketLogFilter) Init(info logr.RuntimeInfo) {
	s.inner.Init(info)
}

func (s *socketLogFilter) Enabled(level int) bool {
	return s.inner.Enabled(level)
}

func (s *socketLogFilter) Info(level int, msg string, keysAndValues ...any) {
	s.inner.Info(level, msg, keysAndValues...)
}

func (s *socketLogFilter) Error(err error, msg string, keysAndValues ...any) {
	if shouldSuppressSocketError(msg, err) {
		return
	}
	s.inner.Error(err, msg, keysAndValues...)
}

func (s *socketLogFilter) WithValues(keysAndValues ...any) logr.LogSink {
	return &socketLogFilter{inner: s.inner.WithValues(keysAndValues...)}
}

func (s *socketLogFilter) WithName(name string) logr.LogSink {
	return &socketLogFilter{inner: s.inner.WithName(name)}
}

func shouldSuppressSocketError(msg string, err error) bool {
	if err == nil {
		return false
	}

	errText := strings.ToLower(err.Error())
	if msg == "failed to get ping writer" && (strings.Contains(errText, "timeout") || strings.Contains(errText, "closed network connection")) {
		return true
	}
	if msg == "failed to close ping writer" && strings.Contains(errText, "closed network connection") {
		return true
	}

	return false
}

func configureSocketLogger() {
	base := stdr.New(log.New(os.Stdout, "", log.LstdFlags|log.Lshortfile))
	socketlogger.ReplaceLogger(logr.New(&socketLogFilter{inner: base.GetSink()}))
}

func rememberConnection(conn socketio.Conn) {
	connectionsMu.Lock()
	userConnections[conn.ID()] = conn
	connectionsMu.Unlock()
}

func rememberPublicID(socketID string, publicID int64) {
	connectionsMu.Lock()
	userPublicIDs[socketID] = publicID
	connectionsMu.Unlock()
}

func forgetPublicID(socketID string) (int64, bool) {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	publicID, ok := userPublicIDs[socketID]
	delete(userPublicIDs, socketID)
	delete(socketSessions, socketID)
	return publicID, ok
}

func forgetConnection(socketID string) (int64, bool) {
	connectionsMu.Lock()
	defer connectionsMu.Unlock()

	delete(userConnections, socketID)
	publicID, ok := userPublicIDs[socketID]
	delete(userPublicIDs, socketID)
	delete(socketSessions, socketID)
	return publicID, ok
}

func snapshotConnections() []socketio.Conn {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()

	connections := make([]socketio.Conn, 0, len(userConnections))
	for _, conn := range userConnections {
		connections = append(connections, conn)
	}
	return connections
}

func clearConnections() {
	connectionsMu.Lock()
	userConnections = make(map[string]socketio.Conn)
	userPublicIDs = make(map[string]int64)
	socketSessions = make(map[string]string)
	connectionsMu.Unlock()
}

func updateUserPresence(db *gorm.DB, socketID string, publicID int64, online bool) error {
	if db == nil {
		return nil
	}
	now := time.Now()
	updateData := map[string]any{
		"last_online": gorm.Expr("CASE WHEN hide_online_status THEN NULL ELSE ?::timestamptz END", now),
		"is_online":   gorm.Expr("? AND NOT hide_online_status", online),
	}
	query := db.Model(&userModel.User{}).Where("public_id = ?", publicID)

	if online {
		updateData["socket_id"] = socketID
		query = query.
			Where("deleted_at IS NULL").
			Where("user_role NOT IN ?", []constants.UserRole{constants.UserRoleBanned, constants.UserRoleDeleted})
	} else {
		updateData["socket_id"] = nil
		query = query.Where("socket_id = ?", socketID)
	}

	result := query.Updates(updateData)
	if result.Error != nil {
		return result.Error
	}
	if online && result.RowsAffected != 1 {
		return errSocketUserNotFound
	}
	return nil
}

func activeChatIDsQuery(db *gorm.DB, publicID int64) *gorm.DB {
	return db.
		Table("chat_participants AS cp").
		Select("cp.chat_id").
		Joins("JOIN users u ON u.id = cp.user_id").
		Where("u.public_id = ?", publicID).
		Where("u.deleted_at IS NULL").
		Where("cp.left_at IS NULL").
		Order("cp.id ASC")
}

func joinAuthenticatedRooms(s socketio.Conn, publicID int64, chatIDs []uuid.UUID) {
	for _, chatID := range chatIDs {
		s.Join(chatID.String())
	}

	s.Join(authenticatedUserRoom(publicID))
	s.Join("news")
	s.Join("notice")
	s.Join("broadcast")
	s.Join("system")
}

func authenticatedUserRoom(publicID int64) string {
	return "user:" + strconv.FormatInt(publicID, 10)
}

func updateUserRooms(s socketio.Conn, db *gorm.DB, publicID int64, join bool) error {
	if err := updateUserPresence(db, s.ID(), publicID, join); err != nil {
		return err
	}
	// go-socket.io removes a disconnecting connection from every room before
	// invoking OnDisconnect, so querying every chat merely to leave again is
	// redundant and makes shutdown proportional to each user's chat count.
	if !join {
		return nil
	}
	if db == nil {
		joinAuthenticatedRooms(s, publicID, nil)
		return nil
	}

	var chatIDs []uuid.UUID
	err := activeChatIDsQuery(db, publicID).Scan(&chatIDs).Error

	if err != nil {
		return err
	}

	joinAuthenticatedRooms(s, publicID, chatIDs)
	return nil
}

func resetSocketAuthentication(s socketio.Conn, db *gorm.DB) {
	previousPublicID, wasAuthenticated := forgetPublicID(s.ID())
	s.LeaveAll()
	if wasAuthenticated {
		_ = updateUserPresence(db, s.ID(), previousPublicID, false)
	}
}

func decodeSocketAuthorization(value string) (ports.SessionIdentity, error) {
	parts := strings.SplitN(strings.TrimSpace(value), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") || strings.TrimSpace(parts[1]) == "" {
		return ports.SessionIdentity{}, errors.New("invalid authorization header")
	}
	return (auth.TokenDecoder{}).DecodeSession(strings.TrimSpace(parts[1]))
}

func socketSessionAllowed(ctx context.Context, db *gorm.DB, identity ports.SessionIdentity) bool {
	if db == nil {
		return true
	} // In-memory socket tests have no persistence.
	var account struct {
		UserRole domainuser.AccountRole
		IsBot    bool
	}
	err := db.WithContext(ctx).Model(&userModel.User{}).Select("user_role", "is_bot").
		Where("id = ? AND public_id = ?", identity.UserID, identity.PublicID).
		Where("(date_of_birth IS NULL OR date_of_birth <= ?)", domainuser.LatestAdultBirthDate(time.Now())).
		Where("NOT EXISTS (?)", db.Model(&userModel.RevokedSession{}).Select("1").Where("session_key = ?", identity.Key)).
		Take(&account).Error
	return err == nil && domainuser.CanAuthenticate(account.UserRole, account.IsBot)
}

func authenticateSocketConnection(s socketio.Conn, db *gorm.DB, authorization string) socketAuthAcknowledgement {
	resetSocketAuthentication(s, db)
	invalid := socketAuthAcknowledgement{Success: false, Error: "invalid_session"}
	identity, err := decodeSocketAuthorization(authorization)
	if err != nil {
		return invalid
	}

	// Register the pending identity before the DB check. A concurrent logout
	// can then invalidate an in-flight handshake before it claims any rooms.
	connectionsMu.Lock()
	socketSessions[s.ID()] = identity.Key
	connectionsMu.Unlock()
	if !socketSessionAllowed(s.Context(), db, identity) {
		forgetPublicID(s.ID())
		return invalid
	}
	err = updateUserRooms(s, db, identity.PublicID, true)
	connectionsMu.Lock()
	accepted := err == nil && socketSessions[s.ID()] == identity.Key
	if accepted {
		userPublicIDs[s.ID()] = identity.PublicID
	} else if socketSessions[s.ID()] == identity.Key {
		delete(socketSessions, s.ID())
	}
	connectionsMu.Unlock()
	if !accepted {
		s.LeaveAll()
		_ = updateUserPresence(db, s.ID(), identity.PublicID, false)
		return invalid
	}
	return socketAuthAcknowledgement{Success: true}
}

// DisconnectSession drops all tabs using this credential, while preserving
// independently authenticated devices belonging to the same account.
func (service *SocketService) DisconnectSession(key string) {
	if key == "" {
		return
	}
	type target struct {
		conn     socketio.Conn
		publicID int64
	}
	var targets []target
	connectionsMu.Lock()
	for id, session := range socketSessions {
		if session != key {
			continue
		}
		if conn := userConnections[id]; conn != nil {
			targets = append(targets, target{conn, userPublicIDs[id]})
		}
		delete(userPublicIDs, id)
		delete(socketSessions, id)
	}
	connectionsMu.Unlock()
	for _, target := range targets {
		target.conn.LeaveAll()
		_ = target.conn.Close()
		if target.publicID > 0 {
			_ = updateUserPresence(service.db, target.conn.ID(), target.publicID, false)
		}
	}
}

func socketHandshakeAuthorization(auth map[string]interface{}) string {
	if auth == nil {
		return ""
	}
	value, _ := auth["token"].(string)
	return strings.TrimSpace(value)
}

func newSocketServer(db *gorm.DB, _ *managers.NotificationManager) *socketio.Server {
	server := socketio.NewServer(&engineio.Options{
		PingInterval: 25 * time.Second,
		PingTimeout:  90 * time.Second,
		Transports: []transport.Transport{
			&polling.Transport{CheckOrigin: allowOriginFunc},
			&websocket.Transport{CheckOrigin: allowOriginFunc},
		},
	})

	server.OnConnect("/", func(s socketio.Conn, auth map[string]interface{}) error {
		fmt.Println("connected:", s.ID())
		rememberConnection(s)
		s.Emit("auth", s.ID())
		if authorization := socketHandshakeAuthorization(auth); authorization != "" {
			s.Emit("auth:ack", authenticateSocketConnection(s, db, authorization))
		}
		return nil
	})

	server.OnEvent("/", "notice", func(s socketio.Conn, msg string) {
		log.Println("notice:", msg)
		s.Emit("reply", "have "+msg)
	})

	server.OnEvent("/", "auth", func(s socketio.Conn, msg string) socketAuthAcknowledgement {
		ack := authenticateSocketConnection(s, db, msg)
		s.Emit("auth:ack", ack)
		return ack
	})

	server.OnEvent("/", "join", func(s socketio.Conn, msg string) {
		fmt.Println("chatJoin:", msg)
		s.Emit("auth", "have "+msg)
	})
	server.OnEvent("/", "init", func(_ socketio.Conn, msg string) {
		fmt.Println("chatInit:", msg)
	})
	server.OnEvent("/", "leave", func(_ socketio.Conn, msg string) {
		fmt.Println("chatLeave:", msg)
	})

	server.OnDisconnect("/", func(s socketio.Conn, reason string, _ map[string]interface{}) {
		publicID, ok := forgetConnection(s.ID())
		if ok && db != nil {
			if err := updateUserRooms(s, db, publicID, false); err != nil {
				fmt.Printf("Error updating user rooms: %v\n", err)
			}
		}
		fmt.Printf("Disconnected: %s reason=%s\n", s.ID(), reason)
	})

	return server
}

func StartServer(addr string, db *gorm.DB, notificationManager *managers.NotificationManager) (*Runtime, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, errors.New("socket listen address is required")
	}

	serverMu.Lock()
	if Server != nil {
		serverMu.Unlock()
		return nil, errors.New("socket server is already running")
	}

	configureSocketLogger()
	server := newSocketServer(db, notificationManager)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		serverMu.Unlock()
		_ = server.Close()
		return nil, fmt.Errorf("listen on socket address %q: %w", addr, err)
	}

	clearConnections()
	Server = server
	serverMu.Unlock()

	mux := http.NewServeMux()
	mux.Handle("/socket.io/", server)
	corsHandler := cors.New(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowCredentials: true,
	}).Handler(mux)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           corsHandler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	runtime := &Runtime{
		socketServer:        server,
		httpServer:          httpServer,
		listener:            listener,
		errors:              make(chan error, 2),
		done:                make(chan struct{}),
		hijackedConnections: make(map[net.Conn]struct{}),
	}
	httpServer.ConnState = runtime.trackHTTPConnection
	runtime.start()
	return runtime, nil
}

func (r *Runtime) trackHTTPConnection(conn net.Conn, state http.ConnState) {
	if r == nil || conn == nil {
		return
	}
	r.hijackedMu.Lock()
	defer r.hijackedMu.Unlock()
	switch state {
	case http.StateHijacked:
		r.hijackedConnections[conn] = struct{}{}
	case http.StateClosed:
		delete(r.hijackedConnections, conn)
	}
}

func (r *Runtime) closeHijackedConnections() error {
	if r == nil {
		return nil
	}
	r.hijackedMu.Lock()
	connections := make([]net.Conn, 0, len(r.hijackedConnections))
	for conn := range r.hijackedConnections {
		connections = append(connections, conn)
	}
	r.hijackedConnections = make(map[net.Conn]struct{})
	r.hijackedMu.Unlock()

	var result error
	for _, conn := range connections {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (r *Runtime) start() {
	r.wg.Add(2)

	go func() {
		defer r.wg.Done()
		if err := r.socketServer.Serve(); err != nil && !errors.Is(err, io.EOF) {
			r.publishError(fmt.Errorf("serve socket.io: %w", err))
			_ = r.httpServer.Close()
		}
	}()

	go func() {
		defer r.wg.Done()
		if err := r.httpServer.Serve(r.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.publishError(fmt.Errorf("serve socket HTTP: %w", err))
			_ = r.socketServer.Close()
		}
	}()

	go func() {
		r.wg.Wait()
		close(r.done)
		close(r.errors)
	}()
}

func (r *Runtime) publishError(err error) {
	if err == nil {
		return
	}
	select {
	case r.errors <- err:
	default:
		log.Printf("socket server error: %v", err)
	}
}

func closeTrackedConnections(ctx context.Context) error {
	connections := snapshotConnections()
	if len(connections) == 0 {
		return nil
	}

	results := make(chan error, len(connections))
	for _, conn := range connections {
		go func(conn socketio.Conn) {
			results <- conn.Close()
		}(conn)
	}

	var closeErrors []error
	for range connections {
		select {
		case err := <-results:
			if err != nil {
				closeErrors = append(closeErrors, err)
			}
		case <-ctx.Done():
			return errors.Join(errors.Join(closeErrors...), ctx.Err())
		}
	}
	return errors.Join(closeErrors...)
}

func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.shutdownOnce.Do(func() {
		// Shutdown closes the listener before waiting for HTTP requests. Run it
		// concurrently so active long-poll and websocket clients can be closed
		// immediately instead of consuming the entire shutdown deadline.
		httpResult := make(chan error, 1)
		go func() {
			httpResult <- r.httpServer.Shutdown(ctx)
		}()

		connectionErr := closeTrackedConnections(ctx)
		hijackedErr := r.closeHijackedConnections()
		httpErr := <-httpResult
		remainingConnectionErr := closeTrackedConnections(ctx)
		remainingHijackedErr := r.closeHijackedConnections()
		socketErr := r.socketServer.Close()

		var waitErr error
		select {
		case <-r.done:
		case <-ctx.Done():
			waitErr = ctx.Err()
		}

		serverMu.Lock()
		if Server == r.socketServer {
			Server = nil
		}
		serverMu.Unlock()
		clearConnections()

		r.shutdownErr = errors.Join(httpErr, connectionErr, hijackedErr, remainingConnectionErr, remainingHijackedErr, socketErr, waitErr)
	})

	return r.shutdownErr
}

// ListenServer preserves the old blocking API while callers migrate to
// StartServer and Runtime.Shutdown.
func ListenServer(db *gorm.DB, notificationManager *managers.NotificationManager) (*socketio.Server, error) {
	runtime, err := StartServer(os.Getenv("SOCKET_PORT"), db, notificationManager)
	if err != nil {
		return nil, err
	}

	serveErr, ok := <-runtime.Errors()
	if !ok {
		return runtime.SocketServer(), nil
	}
	_ = runtime.Shutdown(context.Background())
	return runtime.SocketServer(), serveErr
}

type SocketService struct {
	db              *gorm.DB
	chatBroadcastMu sync.Mutex
}

func NewSocketService(db *gorm.DB) *SocketService {
	return &SocketService{db: db}
}

func currentSocketServer() *socketio.Server {
	serverMu.RLock()
	defer serverMu.RUnlock()
	return Server
}

func (socketService *SocketService) BroadcastToRoom(namespace string, room string, event string, msg string) error {
	server := currentSocketServer()
	if server == nil {
		return fmt.Errorf("socket server is not initialized")
	}
	if chatID, err := uuid.Parse(room); err == nil && socketService.db != nil {
		socketService.chatBroadcastMu.Lock()
		defer socketService.chatBroadcastMu.Unlock()
		if err := socketService.refreshChatParticipants(chatID); err != nil {
			return err
		}
	}
	server.BroadcastToRoom(namespace, room, event, msg)

	return nil
}

// Refresh before every chat broadcast so additions take effect on existing
// connections and departed members cannot continue receiving room traffic.
func (s *SocketService) refreshChatParticipants(chatID uuid.UUID) error {
	var publicIDs []int64
	err := s.db.Table("chat_participants AS cp").Select("u.public_id").
		Joins("JOIN users u ON u.id = cp.user_id").Joins("JOIN chats c ON c.id = cp.chat_id").
		Where("cp.chat_id = ? AND cp.left_at IS NULL AND u.deleted_at IS NULL AND c.deleted_at IS NULL", chatID).Where("u.user_role NOT IN ?", []constants.UserRole{constants.UserRoleBanned, constants.UserRoleDeleted, constants.UserRolePending}).Pluck("u.public_id", &publicIDs).Error
	members := make(map[int64]bool, len(publicIDs))
	if err == nil {
		for _, id := range publicIDs {
			members[id] = true
		}
	}
	applyChatParticipantRooms(chatID.String(), members)
	return err
}

func applyChatParticipantRooms(room string, members map[int64]bool) {
	connectionsMu.RLock()
	defer connectionsMu.RUnlock()
	for socketID, conn := range userConnections {
		publicID, authenticated := userPublicIDs[socketID]
		if authenticated && members[publicID] {
			conn.Join(room)
		} else {
			conn.Leave(room)
		}
	}
}

func encodePrivatePhotoRealtimeEvent(event ports.PrivatePhotoRealtimeEnvelope) (string, error) {
	if event.Version != ports.PrivatePhotoRealtimeVersion {
		return "", errors.New("unsupported private photo event version")
	}
	if _, err := uuid.Parse(event.EventID); err != nil {
		return "", errors.New("invalid private photo event ID")
	}
	if event.OccurredAt.IsZero() {
		return "", errors.New("private photo event timestamp is required")
	}
	switch event.Type {
	case ports.PrivatePhotoEventAlbumChanged,
		ports.PrivatePhotoEventMediaProcessingUpdated,
		ports.PrivatePhotoEventAccessRequested,
		ports.PrivatePhotoEventAccessUpdated,
		ports.PrivatePhotoEventAccessRevoked,
		ports.PrivatePhotoEventAccessInvalidated:
	default:
		return "", errors.New("unsupported private photo event type")
	}
	for _, value := range []string{event.Data.OwnerID, event.Data.ViewerID, event.Data.RequestID, event.Data.PhotoID} {
		if value == "" {
			continue
		}
		publicID, err := strconv.ParseInt(value, 10, 64)
		if err != nil || publicID <= 0 {
			return "", errors.New("invalid private photo event public ID")
		}
	}
	if event.Data.OwnerID == "" {
		return "", errors.New("private photo event owner is required")
	}
	switch event.Data.Status {
	case "", "pending", "approved", "denied", "ready", "failed":
	default:
		return "", errors.New("invalid private photo event status")
	}

	payload, err := json.Marshal(event)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

func (socketService *SocketService) PublishPrivatePhotoEvent(
	ctx context.Context,
	recipientPublicIDs []int64,
	event ports.PrivatePhotoRealtimeEnvelope,
) error {
	_ = ctx // Mutations are already committed; delivery remains best effort even if the request context was canceled.
	payload, err := encodePrivatePhotoRealtimeEvent(event)
	if err != nil {
		return err
	}
	server := currentSocketServer()
	if server == nil {
		return errors.New("socket server is not initialized")
	}

	seen := make(map[int64]struct{}, len(recipientPublicIDs))
	for _, publicID := range recipientPublicIDs {
		if publicID <= 0 {
			continue
		}
		if _, exists := seen[publicID]; exists {
			continue
		}
		seen[publicID] = struct{}{}
		server.BroadcastToRoom("/", authenticatedUserRoom(publicID), ports.PrivatePhotoRealtimeSocketEvent, payload)
	}
	return nil
}

// PublishWalletChange invalidates the private wallet without financial data.
func (socketService *SocketService) PublishWalletChange(recipient int64) {
	if server := currentSocketServer(); server != nil && recipient > 0 {
		server.BroadcastToRoom("/", authenticatedUserRoom(recipient), "wallet.changed", map[string]string{"type": "wallet"})
	}
}

// PublishInboxChange only signals a refresh. The authenticated inbox API supplies the content.
func (socketService *SocketService) PublishInboxChange(recipient int64, kind string) {
	if server := currentSocketServer(); server != nil && recipient > 0 {
		server.BroadcastToRoom("/", authenticatedUserRoom(recipient), "notification", map[string]string{"type": kind})
	}
}

func (socketService *SocketService) BroadcastToNamespace(namespace string, event string, msg string) bool {
	server := currentSocketServer()
	return server != nil && server.BroadcastToNamespace(namespace, event, msg)

}

func (socketService *SocketService) SendMessageToUser(userId uuid.UUID, event string, message string) error {
	/*
		userRepo := &db.UserRepositoryImpl{DB: repo.DB}
		user, err := userRepo.GetUser(&models.User{ID: userID})
		if err != nil {
			return errors.New("User not found")
		}
		if conn, ok := userConnections[*user.SocketID]; ok {
			conn.Emit(event, message)
			return nil
		}*/
	return nil
}

func (s *SocketService) UpdateUserRooms(conn socketio.Conn, publicID int64, join bool) error {
	return updateUserRooms(conn, s.db, publicID, join)
}
