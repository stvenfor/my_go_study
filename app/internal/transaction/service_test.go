package transaction

import (
	"context"
	"errors"
	"testing"

	"model/entity"
)

type stubTxRepo struct{}

func (stubTxRepo) List(context.Context, string, string, entity.TransactionFilter) ([]entity.Transaction, error) {
	return nil, nil
}
func (stubTxRepo) ListPage(context.Context, string, string, entity.TransactionFilter) ([]entity.Transaction, int64, error) {
	return nil, 0, nil
}
func (stubTxRepo) GetByID(context.Context, string, string, int64) (*entity.Transaction, error) {
	return nil, nil
}
func (stubTxRepo) Create(_ context.Context, _, userID string, input entity.CreateTransactionInput) (*entity.Transaction, error) {
	uid := userID
	return &entity.Transaction{ID: 7, UserID: &uid, Type: input.Type, Category: input.Category, Amount: input.Amount, Date: input.Date, Note: input.Note}, nil
}
func (stubTxRepo) Update(_ context.Context, _, userID string, id int64, input entity.UpdateTransactionInput) (*entity.Transaction, error) {
	uid := userID
	t := &entity.Transaction{ID: id, UserID: &uid, Type: "expense", Category: "x", Amount: 1, Date: "2026-01-01"}
	if input.Category != nil {
		t.Category = *input.Category
	}
	return t, nil
}
func (stubTxRepo) Delete(context.Context, string, string, int64) error { return nil }

type mockSearchStore struct {
	indexed   int
	deleted   int
	indexErr  error
	searchQ   string
	searchUID string
}

func (m *mockSearchStore) Index(context.Context, *entity.Transaction) error {
	m.indexed++
	return m.indexErr
}
func (m *mockSearchStore) Delete(_ context.Context, _ int64) error {
	m.deleted++
	return nil
}
func (m *mockSearchStore) SearchPage(_ context.Context, q SearchQuery) (*SearchResult, error) {
	m.searchUID = q.UserID
	m.searchQ = q.Q
	uid := q.UserID
	return &SearchResult{
		Items: []SearchHit{{Transaction: entity.Transaction{ID: 1, UserID: &uid, Type: "expense", Category: "餐饮", Note: &q.Q}}},
		Total: 1,
	}, nil
}
func (m *mockSearchStore) Bulk(context.Context, []BulkAction) error { return nil }

// outboxRepo 模拟「写事务内已落 outbox」的 Postgres 仓储。
type outboxRepo struct{ stubTxRepo }

func (outboxRepo) CommitsSearchOutbox() bool { return true }

func TestTransactionCreateIndexesBestEffort(t *testing.T) {
	uc := NewService(stubTxRepo{})
	store := &mockSearchStore{indexErr: errors.New("es down")}
	uc.SetSearchStore(store, nil)

	item, err := uc.Create(context.Background(), "tok", "u1", entity.CreateTransactionInput{
		Type: "expense", Category: "餐饮", Amount: 10, Date: "2026-09-28",
	})
	if err != nil {
		t.Fatalf("create must not fail when ES down: %v", err)
	}
	if item == nil || item.ID != 7 {
		t.Fatalf("item=%v", item)
	}
	if store.indexed != 1 {
		t.Fatalf("indexed=%d", store.indexed)
	}
}

func TestTransactionSearchUsesSessionUser(t *testing.T) {
	uc := NewService(stubTxRepo{})
	store := &mockSearchStore{}
	uc.SetSearchStore(store, nil)

	items, err := uc.Search(context.Background(), "session-user", "午饭", 10)
	if err != nil {
		t.Fatal(err)
	}
	if store.searchUID != "session-user" || store.searchQ != "午饭" {
		t.Fatalf("store got uid=%q q=%q", store.searchUID, store.searchQ)
	}
	if len(items) != 1 {
		t.Fatalf("len=%d", len(items))
	}
}

func TestTransactionSearchUnavailable(t *testing.T) {
	uc := NewService(stubTxRepo{})
	_, err := uc.Search(context.Background(), "u", "q", 10)
	if !errors.Is(err, ErrSearchUnavailable) {
		t.Fatalf("err=%v", err)
	}
}

func TestTransactionCreateSkipsInlineIndexWhenOutboxCommitted(t *testing.T) {
	uc := NewService(outboxRepo{})
	store := &mockSearchStore{}
	uc.SetSearchStore(store, nil)

	if _, err := uc.Create(context.Background(), "tok", "u1", entity.CreateTransactionInput{
		Type: "expense", Category: "餐饮", Amount: 10, Date: "2026-09-28",
	}); err != nil {
		t.Fatal(err)
	}
	if store.indexed != 0 {
		t.Fatalf("outbox 仓储不应再同步写 ES, indexed=%d", store.indexed)
	}
}
