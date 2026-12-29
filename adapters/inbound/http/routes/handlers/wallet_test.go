package handlers

import (
	"context"
	"core/application/ports"
	"core/application/types"
	"core/application/usecases"
	"core/models"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type walletTestRepo struct {
	ports.PaymentRepository
	owner  uuid.UUID
	cursor *types.MatchListCursor
	limit  int
	result types.WalletPage
	err    error
}

func (r *walletTestRepo) Transactions(_ context.Context, owner uuid.UUID, cursor *types.MatchListCursor, limit int) (types.WalletPage, error) {
	r.owner, r.cursor, r.limit = owner, cursor, limit
	return r.result, r.err
}

func TestWalletAuthorizationAndPrecision(t *testing.T) {
	actor := &models.User{ID: uuid.New()}
	when := time.Now().UTC().Truncate(time.Microsecond)
	id := uuid.New()
	key, err := types.NewTimeUUIDCursor(when, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		actor  *models.User
		fields map[string]string
		status int
	}{
		{"guest", nil, nil, 401},
		{"invalid cursor", actor, map[string]string{"cursor": "not-a-cursor"}, 400},
		{"negative limit", actor, map[string]string{"limit": "-1"}, 400},
		{"high limit", actor, map[string]string{"limit": "101"}, 400},
		{"zero limit", actor, map[string]string{"limit": "0"}, 400},
		{"bad limit", actor, map[string]string{"limit": "abc"}, 400},
		{"persistence error", actor, nil, 500},
		{"first page", actor, map[string]string{"user_id": uuid.NewString()}, 200},
		{"next page", actor, map[string]string{"cursor": *key, "limit": "5"}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &walletTestRepo{result: types.WalletPage{
				Balance: decimal.RequireFromString("12345678901234567890.012345678912345678"),
				Entries: []types.WalletEntry{{ID: id, Kind: "gift", Amount: decimal.RequireFromString("0.000000000000000001"), CreatedAt: when}},
				Next:    &types.MatchListCursor{OccurredAt: when, DetailID: id},
			}}
			if tc.status == 500 {
				repo.err = errors.New("private failure")
			}
			service := usecases.NewPaymentService(repo, nil, nil, nil)
			res := performMultipartHandlerRequest(t, HandleWalletTransactions(service), tc.actor, tc.fields, nil)
			defer closeHandlerResponse(t, res)
			data, _ := io.ReadAll(res.Body)
			body := string(data)
			if res.StatusCode != tc.status || strings.Contains(body, "private failure") || strings.Contains(body, actor.ID.String()) {
				t.Fatalf("status=%d response=%s", res.StatusCode, body)
			}
			if tc.status < 500 && tc.status != 200 && repo.owner != uuid.Nil {
				t.Fatal("invalid request reached repository")
			}
			if tc.status != 200 {
				return
			}
			if repo.owner != actor.ID || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
				t.Fatalf("wrong user or caching headers %v", res.Header)
			}
			if tc.fields["cursor"] != "" {
				if repo.cursor == nil || !repo.cursor.OccurredAt.Equal(when) || repo.cursor.DetailID != id || repo.limit != 5 {
					t.Fatal("wrong page")
				}
			} else if repo.cursor != nil || repo.limit != 20 {
				t.Fatal("wrong default page")
			}
			for _, value := range []string{`"balance":"12345678901234567890.012345678912345678"`, `"amount":"0.000000000000000001"`, `"incoming":false`, `"transactions":[`, *key} {
				if !strings.Contains(body, value) {
					t.Errorf("missing %s in %s", value, body)
				}
			}
		})
	}
}
