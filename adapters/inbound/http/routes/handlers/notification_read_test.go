package handlers

import (
	"context"
	"core/application/ports"
	"core/application/usecases"
	"core/models"
	"core/models/notifications"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type inboxTestRepo struct {
	ports.NotificationRepository
	userID, id uuid.UUID
	all        bool
	err        error
}

func (r *inboxTestRepo) MarkNotificationAsRead(_ context.Context, userID, id uuid.UUID, all bool) (int64, error) {
	r.userID, r.id, r.all = userID, id, all
	return 1, r.err
}

func TestNotificationReadRequiresExplicitScopeAndAuthenticatedOwner(t *testing.T) {
	actor := &models.User{ID: uuid.New()}
	id := uuid.New()
	for _, tc := range []struct {
		name    string
		actor   *models.User
		fields  map[string]string
		failure error
		status  int
	}{
		{"unauthorized", nil, map[string]string{"all": "true"}, nil, 401},
		{"missing", actor, nil, nil, 400},
		{"blank", actor, map[string]string{"notification_id": uuid.Nil.String()}, nil, 400},
		{"bad uuid", actor, map[string]string{"notification_id": "bad"}, nil, 400},
		{"ambiguous", actor, map[string]string{"notification_id": id.String(), "all": "true"}, nil, 400},
		{"other account", actor, map[string]string{"notification_id": id.String()}, ports.ErrNotFound, 404},
		{"db failure", actor, map[string]string{"all": "true"}, errors.New("internal"), 500},
		{"single", actor, map[string]string{"notification_id": id.String(), "user_id": uuid.NewString()}, nil, 200},
		{"all", actor, map[string]string{"all": "true", "user_id": uuid.NewString()}, nil, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &inboxTestRepo{err: tc.failure}
			res := performMultipartHandlerRequest(t, HandleMarkNotificationsSeen(usecases.NewNotificationsService(repo)), tc.actor, tc.fields, nil)
			defer closeHandlerResponse(t, res)
			if res.StatusCode != tc.status {
				t.Fatalf("status=%d want %d", res.StatusCode, tc.status)
			}
			if tc.status == 400 || tc.status == 401 {
				if repo.userID != uuid.Nil {
					t.Fatal("invalid request reached repository")
				}
				return
			}
			if repo.userID != actor.ID || repo.all != (tc.fields["all"] == "true") || (!repo.all && repo.id != id) {
				t.Fatalf("wrong scope %+v", repo)
			}
			body, _ := io.ReadAll(res.Body)
			if (tc.status == 200) != strings.Contains(string(body), `"is_read":true`) {
				t.Fatalf("wrong response %s", body)
			}
		})
	}
}

func TestInboxViewOnlyIncludesPublicSenderFields(t *testing.T) {
	socket := "secret-socket"
	n := &notifications.Notification{ID: uuid.New(), UserID: uuid.New(), Sender: &models.User{ID: uuid.New(), PublicID: 123, SocketID: &socket, UserName: "sender"}}
	data, err := json.Marshal(usecases.InboxNotification(n, 456))
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, secret := range []string{n.Sender.ID.String(), n.UserID.String(), socket, "wallet", "socket_id", "preferences_flags"} {
		if strings.Contains(got, secret) {
			t.Errorf("leaked %s", secret)
		}
	}
	if !strings.Contains(got, n.ID.String()) || !strings.Contains(got, `"public_id":"123"`) {
		t.Fatalf("missing public fields %s", got)
	}
}
