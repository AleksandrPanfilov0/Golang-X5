package memory_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/memory"
	"example.com/order-service/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOrderRepository_CRUDAndIsolation(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewOrderRepository()

	list, err := repo.List(ctx)
	require.NoError(t, err)
	require.NotNil(t, list)
	require.Empty(t, list)

	_, err = repo.GetByID(ctx, 1)
	require.ErrorIs(t, err, order.ErrOrderNotFound)

	_, err = repo.Update(ctx, order.Order{ID: 999, Status: order.StatusProcessing})
	require.ErrorIs(t, err, order.ErrOrderNotFound)

	now := time.Now()
	input := order.Order{
		Items:      []order.Item{{Name: "Keyboard", Quantity: 1, Price: 500000}},
		TotalPrice: 500000,
		Status:     order.StatusNew,
		CreatedAt:  now,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: now}},
	}
	created, err := repo.Create(ctx, input)
	require.NoError(t, err)
	require.Equal(t, int64(1), created.ID)

	//мутации снаружи не должны менять сохранённые слайсы
	input.Items[0].Name = "Changed"
	created.History[0].Status = order.StatusCancelled

	got, err := repo.GetByID(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "Keyboard", got.Items[0].Name)
	require.Equal(t, order.StatusNew, got.History[0].Status)

	_, err = repo.Create(ctx, input)
	require.NoError(t, err)

	all, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.Equal(t, int64(1), all[0].ID)
	require.Equal(t, int64(2), all[1].ID)

	//отменённый контекст сразу отдаёт ошибку
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = repo.Create(canceledCtx, input)
	require.ErrorIs(t, err, context.Canceled)
	_, err = repo.GetByID(canceledCtx, 1)
	require.ErrorIs(t, err, context.Canceled)
	_, err = repo.List(canceledCtx)
	require.ErrorIs(t, err, context.Canceled)
	_, err = repo.Update(canceledCtx, got)
	require.ErrorIs(t, err, context.Canceled)
}

func TestOrderRepository_ConcurrentStatusTransition(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewOrderRepository()
	svc := service.NewOrderService(repo)

	created, err := svc.Create(ctx, order.CreateOrderInput{
		Items: []order.Item{{Name: "Keyboard", Quantity: 1, Price: 500000}},
	})
	require.NoError(t, err)

	//гонки
	for _, tc := range []struct {
		name string
		pick func(i int) order.Status
	}{
		{
			name: "одинаковый целевой статус new -> processing",
			pick: func(_ int) order.Status { return order.StatusProcessing },
		},
		{
			name: "конфликт конечных статусов processing -> completed/cancelled",
			pick: func(i int) order.Status {
				if i%2 == 0 {
					return order.StatusCompleted
				}
				return order.StatusCancelled
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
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

					_, err := svc.UpdateStatus(ctx, created.ID, tc.pick(idx))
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
		})
	}
}
