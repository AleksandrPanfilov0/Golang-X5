package postgres_test

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"github.com/stretchr/testify/require"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL не задан, пропускаем интеграционные тесты")
	}

	ctx := context.Background()
	db, err := postgres.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	require.NoError(t, postgres.Migrate(ctx, db, "up"))
	require.NoError(t, postgres.Migrate(ctx, db, "up"))
	_, err = db.ExecContext(ctx, `TRUNCATE TABLE orders RESTART IDENTITY CASCADE`)
	require.NoError(t, err)

	return db
}

func TestOrderRepository_IntegrationCRUDAndHistory(t *testing.T) {
	db := openTestDB(t)
	repo := postgres.NewOrderRepository(db)
	ctx := context.Background()
	empty, err := repo.List(ctx)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	_, err = repo.GetByID(ctx, 999)
	require.ErrorIs(t, err, order.ErrOrderNotFound)
	_, err = repo.Update(ctx, order.Order{ID: 999, Status: order.StatusProcessing})
	require.ErrorIs(t, err, order.ErrOrderNotFound)
	t0 := time.Now().Truncate(time.Microsecond)
	created1, err := repo.Create(ctx, order.Order{
		Items: []order.Item{
			{Name: "Keyboard", Quantity: 2, Price: 500000},
			{Name: "Mouse", Quantity: 1, Price: 150000},
		},
		TotalPrice: 1150000,
		Status:     order.StatusNew,
		CreatedAt:  t0,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: t0}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), created1.ID)

	got, err := repo.GetByID(ctx, created1.ID)
	require.NoError(t, err)
	require.Equal(t, created1.ID, got.ID)
	require.Equal(t, created1.Items, got.Items)
	require.Equal(t, created1.TotalPrice, got.TotalPrice)
	require.Equal(t, created1.Status, got.Status)
	require.True(t, created1.CreatedAt.Equal(got.CreatedAt))
	require.Len(t, got.History, 1)

	//второй заказ для проверки порядка создания в list
	t1 := t0.Add(time.Second)
	created2, err := repo.Create(ctx, order.Order{
		Items:      []order.Item{{Name: "Monitor", Quantity: 1, Price: 2000000}},
		TotalPrice: 2000000,
		Status:     order.StatusNew,
		CreatedAt:  t1,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: t1}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), created2.ID)

	list, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, int64(1), list[0].ID)
	require.Equal(t, int64(2), list[1].ID)

	//обновляем статус и добавляем запись в историю
	got.Status = order.StatusProcessing
	got.History = append(got.History, order.StatusChange{
		Status:    order.StatusProcessing,
		ChangedAt: t0.Add(2 * time.Second),
	})
	updated, err := repo.Update(ctx, got)
	require.NoError(t, err)
	require.Equal(t, order.StatusProcessing, updated.Status)
	require.Len(t, updated.History, 2)

	reFetched, err := repo.GetByID(ctx, created1.ID)
	require.NoError(t, err)
	require.Equal(t, order.StatusProcessing, reFetched.Status)
	require.Len(t, reFetched.History, 2)
	require.Equal(t, order.StatusNew, reFetched.History[0].Status)
	require.Equal(t, order.StatusProcessing, reFetched.History[1].Status)
	require.False(t, reFetched.History[1].ChangedAt.Before(reFetched.History[0].ChangedAt))
}

func TestOrderRepository_TransactionRollback(t *testing.T) {
	db := openTestDB(t)
	repo := postgres.NewOrderRepository(db)
	ctx := context.Background()

	//нарушаем CHECK на order_items
	now := time.Now()
	_, err := repo.Create(ctx, order.Order{
		Items:      []order.Item{{Name: "Keyboard", Quantity: 0, Price: 500000}},
		TotalPrice: 500000,
		Status:     order.StatusNew,
		CreatedAt:  now,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: now}},
	})
	require.Error(t, err)

	orders, err := repo.List(ctx)
	require.NoError(t, err)
	require.Empty(t, orders)
}

func TestOrderRepository_ConcurrentStatusTransition(t *testing.T) {
	db := openTestDB(t)
	repo := postgres.NewOrderRepository(db)
	svc := service.NewOrderService(repo)
	ctx := context.Background()

	created, err := svc.Create(ctx, order.CreateOrderInput{
		Items: []order.Item{{Name: "Keyboard", Quantity: 1, Price: 500000}},
	})
	require.NoError(t, err)

	//new -> processing; processing -> completed/cancelled
	for _, pick := range []func(int) order.Status{
		func(_ int) order.Status { return order.StatusProcessing },
		func(i int) order.Status {
			if i%2 == 0 {
				return order.StatusCompleted
			}
			return order.StatusCancelled
		},
	} {
		const workers = 10
		var okCount atomic.Int32
		var conflictCount atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start

				_, err := svc.UpdateStatus(ctx, created.ID, pick(idx))
				if err == nil {
					okCount.Add(1)
					return
				}
				require.ErrorIs(t, err, order.ErrInvalidStatusTransition)
				conflictCount.Add(1)
			}(i)
		}

		close(start)
		wg.Wait()

		require.Equal(t, int32(1), okCount.Load())
		require.Equal(t, int32(workers-1), conflictCount.Load())
	}
}
