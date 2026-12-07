package service_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/service"
	"github.com/stretchr/testify/require"
)

type repoTest struct {
	orders    map[int64]order.Order
	ids       []int64
	nextID    int64
	createErr error
	listErr   error
	updateErr error
	nilList   bool
}

func newRepoTest(initial ...order.Order) *repoTest {
	repo := &repoTest{
		orders: make(map[int64]order.Order),
		ids:    make([]int64, 0, len(initial)),
		nextID: 1,
	}
	for _, o := range initial {
		repo.orders[o.ID] = o
		repo.ids = append(repo.ids, o.ID)
		if o.ID >= repo.nextID {
			repo.nextID = o.ID + 1
		}
	}
	return repo
}

func (r *repoTest) Create(_ context.Context, value order.Order) (order.Order, error) {
	if r.createErr != nil {
		return order.Order{}, r.createErr
	}
	value.ID = r.nextID
	r.nextID++
	r.orders[value.ID] = value
	r.ids = append(r.ids, value.ID)
	return value, nil
}

func (r *repoTest) GetByID(_ context.Context, id int64) (order.Order, error) {
	found, ok := r.orders[id]
	if !ok {
		return order.Order{}, order.ErrOrderNotFound
	}
	return found, nil
}

func (r *repoTest) List(_ context.Context) ([]order.Order, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	if r.nilList {
		return nil, nil
	}
	res := make([]order.Order, 0, len(r.ids))
	for _, id := range r.ids {
		res = append(res, r.orders[id])
	}
	return res, nil
}

func (r *repoTest) Update(_ context.Context, value order.Order) (order.Order, error) {
	if r.updateErr != nil {
		return order.Order{}, r.updateErr
	}
	if _, ok := r.orders[value.ID]; !ok {
		return order.Order{}, order.ErrOrderNotFound
	}
	r.orders[value.ID] = value
	return value, nil
}

func TestOrderService_Create(t *testing.T) {
	repoErr := errors.New("ошибка базы")

	tests := []struct {
		name      string
		items     []order.Item
		createErr error
		wantErr   error
		wantTotal int64
	}{
		{
			name: "успешное создание и расчёт суммы",
			items: []order.Item{
				{Name: "Keyboard", Quantity: 2, Price: 500000},
				{Name: "Mouse", Quantity: 3, Price: 150000},
			},
			wantTotal: 1450000,
		},
		{name: "пустой слайс позиций", items: []order.Item{}, wantErr: order.ErrInvalidOrder},
		{name: "nil вместо позиций", items: nil, wantErr: order.ErrInvalidOrder},
		{name: "пустое название товара", items: []order.Item{{Name: "", Quantity: 1, Price: 1000}}, wantErr: order.ErrInvalidOrder},
		{name: "название из пробелов", items: []order.Item{{Name: "   \t", Quantity: 1, Price: 1000}}, wantErr: order.ErrInvalidOrder},
		{name: "нулевое количество", items: []order.Item{{Name: "Keyboard", Quantity: 0, Price: 1000}}, wantErr: order.ErrInvalidOrder},
		{name: "отрицательное количество", items: []order.Item{{Name: "Keyboard", Quantity: -2, Price: 1000}}, wantErr: order.ErrInvalidOrder},
		{name: "нулевая цена", items: []order.Item{{Name: "Keyboard", Quantity: 1, Price: 0}}, wantErr: order.ErrInvalidOrder},
		{name: "отрицательная цена", items: []order.Item{{Name: "Keyboard", Quantity: 1, Price: -500}}, wantErr: order.ErrInvalidOrder},
		{name: "переполнение при умножении", items: []order.Item{{Name: "Keyboard", Quantity: 2, Price: math.MaxInt64}}, wantErr: order.ErrInvalidOrder},
		{name: "переполнение общей суммы", items: []order.Item{{Name: "Keyboard", Quantity: 1, Price: math.MaxInt64}, {Name: "Mouse", Quantity: 1, Price: 1}}, wantErr: order.ErrInvalidOrder},
		{name: "ошибка репозитория", items: []order.Item{{Name: "Keyboard", Quantity: 1, Price: 1000}}, createErr: repoErr, wantErr: repoErr},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepoTest()
			repo.createErr = tc.createErr
			svc := service.NewOrderService(repo)

			created, err := svc.Create(context.Background(), order.CreateOrderInput{Items: tc.items})
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, int64(1), created.ID)
			require.Equal(t, tc.wantTotal, created.TotalPrice)
			require.Equal(t, order.StatusNew, created.Status)
			require.Len(t, created.History, 1)
			require.Equal(t, order.StatusNew, created.History[0].Status)
			require.Equal(t, created.CreatedAt, created.History[0].ChangedAt)
		})
	}
}

func TestOrderService_GetByID(t *testing.T) {
	existing := order.Order{ID: 42, Status: order.StatusNew, TotalPrice: 1200000}
	svc := service.NewOrderService(newRepoTest(existing))

	tests := []struct {
		name    string
		id      int64
		wantErr error
	}{
		{name: "существующий заказ", id: 42},
		{name: "отсутствующий заказ", id: 999, wantErr: order.ErrOrderNotFound},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.GetByID(context.Background(), tc.id)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, existing, got)
		})
	}
}

func TestOrderService_List(t *testing.T) {
	repoErr := errors.New("ошибка списка")
	o1 := order.Order{ID: 1, Status: order.StatusNew}
	o2 := order.Order{ID: 2, Status: order.StatusProcessing}

	tests := []struct {
		name    string
		repo    *repoTest
		wantLen int
		wantErr error
	}{
		{name: "список заказов", repo: newRepoTest(o1, o2), wantLen: 2},
		{name: "пустой список", repo: newRepoTest(), wantLen: 0},
		{name: "nil из репозитория становится пустым слайсом", repo: &repoTest{nilList: true}, wantLen: 0},
		{name: "ошибка репозитория", repo: &repoTest{listErr: repoErr}, wantErr: repoErr},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := service.NewOrderService(tc.repo).List(context.Background())
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Len(t, got, tc.wantLen)
		})
	}
}

func TestOrderService_UpdateStatus(t *testing.T) {
	now := time.Now()
	updateErr := errors.New("ошибка обновления")

	tests := []struct {
		name      string
		id        int64
		from      order.Status
		to        order.Status
		updateErr error
		wantErr   error
	}{
		{name: "new в processing", id: 1, from: order.StatusNew, to: order.StatusProcessing},
		{name: "new в cancelled", id: 1, from: order.StatusNew, to: order.StatusCancelled},
		{name: "processing в completed", id: 1, from: order.StatusProcessing, to: order.StatusCompleted},
		{name: "processing в cancelled", id: 1, from: order.StatusProcessing, to: order.StatusCancelled},
		{name: "невалидный статус", id: 1, from: order.StatusNew, to: order.Status("shipped"), wantErr: order.ErrInvalidStatus},
		{name: "заказ не найден", id: 999, from: order.StatusNew, to: order.StatusProcessing, wantErr: order.ErrOrderNotFound},
		{name: "запрет new в completed", id: 1, from: order.StatusNew, to: order.StatusCompleted, wantErr: order.ErrInvalidStatusTransition},
		{name: "повторный статус new в new", id: 1, from: order.StatusNew, to: order.StatusNew, wantErr: order.ErrInvalidStatusTransition},
		{name: "запрет processing в new", id: 1, from: order.StatusProcessing, to: order.StatusNew, wantErr: order.ErrInvalidStatusTransition},
		{name: "повторный статус processing в processing", id: 1, from: order.StatusProcessing, to: order.StatusProcessing, wantErr: order.ErrInvalidStatusTransition},
		{name: "из completed в cancelled", id: 1, from: order.StatusCompleted, to: order.StatusCancelled, wantErr: order.ErrInvalidStatusTransition},
		{name: "из completed в processing", id: 1, from: order.StatusCompleted, to: order.StatusProcessing, wantErr: order.ErrInvalidStatusTransition},
		{name: "из cancelled в new", id: 1, from: order.StatusCancelled, to: order.StatusNew, wantErr: order.ErrInvalidStatusTransition},
		{name: "из cancelled в completed", id: 1, from: order.StatusCancelled, to: order.StatusCompleted, wantErr: order.ErrInvalidStatusTransition},
		{name: "ошибка репозитория при обновлении", id: 1, from: order.StatusNew, to: order.StatusProcessing, updateErr: updateErr, wantErr: updateErr},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepoTest(order.Order{
				ID:      1,
				Status:  tc.from,
				History: []order.StatusChange{{Status: tc.from, ChangedAt: now}},
			})
			repo.updateErr = tc.updateErr

			updated, err := service.NewOrderService(repo).UpdateStatus(context.Background(), tc.id, tc.to)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.to, updated.Status)
			require.Len(t, updated.History, 2)
			require.Equal(t, tc.to, updated.History[1].Status)
		})
	}
}

func TestOrderService_History(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)

	tests := []struct {
		name         string
		id           int64
		order        *order.Order
		doTransition bool
		wantStatuses []order.Status
		wantErr      error
	}{
		{
			name:         "история после переходов по порядку",
			id:           1,
			order:        &order.Order{ID: 1, Status: order.StatusNew, History: []order.StatusChange{{Status: order.StatusNew, ChangedAt: t0}}},
			doTransition: true,
			wantStatuses: []order.Status{order.StatusNew, order.StatusProcessing, order.StatusCompleted},
		},
		{
			name: "сортировка истории по времени",
			id:   2,
			order: &order.Order{
				ID:     2,
				Status: order.StatusCompleted,
				History: []order.StatusChange{
					{Status: order.StatusCompleted, ChangedAt: t2},
					{Status: order.StatusNew, ChangedAt: t0},
					{Status: order.StatusProcessing, ChangedAt: t1},
				},
			},
			wantStatuses: []order.Status{order.StatusNew, order.StatusProcessing, order.StatusCompleted},
		},
		{
			name:    "заказ не найден",
			id:      999,
			wantErr: order.ErrOrderNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepoTest()
			if tc.order != nil {
				repo = newRepoTest(*tc.order)
			}
			svc := service.NewOrderService(repo)

			if tc.doTransition {
				_, err := svc.UpdateStatus(context.Background(), tc.id, order.StatusProcessing)
				require.NoError(t, err)
				_, err = svc.UpdateStatus(context.Background(), tc.id, order.StatusCompleted)
				require.NoError(t, err)
			}

			history, err := svc.History(context.Background(), tc.id)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			require.Len(t, history, len(tc.wantStatuses))
			for i, want := range tc.wantStatuses {
				require.Equal(t, want, history[i].Status)
				if i > 0 {
					require.False(t, history[i].ChangedAt.Before(history[i-1].ChangedAt))
				}
			}
		})
	}
}
