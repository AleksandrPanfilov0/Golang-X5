package memory

import (
	"context"
	"sync"

	"example.com/order-service/internal/order"
)

// тут храним все заказы в памяти. мьютекс чтобы горутины не подрались за слайс и счётчик
type OrderRepository struct {
	mu     sync.RWMutex
	items  []order.Order
	nextID int64
}

func NewOrderRepository() *OrderRepository {
	return &OrderRepository{
		items:  make([]order.Order, 0),
		nextID: 1,
	}
}

// новый id, сохраняем копию в память
func (r *OrderRepository) Create(_ context.Context, value order.Order) (order.Order, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stored := cloneOrder(value)
	stored.ID = r.nextID
	r.nextID++
	r.items = append(r.items, stored)
	return cloneOrder(stored), nil
}

// серчим заказ по id
func (r *OrderRepository) GetByID(_ context.Context, id int64) (order.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, item := range r.items {
		if item.ID == id {
			return cloneOrder(item), nil
		}
	}
	return order.Order{}, order.ErrOrderNotFound
}

func (r *OrderRepository) List(_ context.Context) ([]order.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]order.Order, 0, len(r.items))
	for _, item := range r.items {
		result = append(result, cloneOrder(item))
	}

	return result, nil
}

// серчим заказ по id и перезаписываем
func (r *OrderRepository) Update(_ context.Context, value order.Order) (order.Order, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for i, item := range r.items {
		if item.ID == value.ID {
			stored := cloneOrder(value)
			r.items[i] = stored
			return cloneOrder(stored), nil
		}
	}

	return order.Order{}, order.ErrOrderNotFound
}

// копия заказа, отдельно пересоздаём слайсы
func cloneOrder(value order.Order) order.Order {
	cloned := value

	cloned.Items = make([]order.Item, len(value.Items))
	copy(cloned.Items, value.Items)

	cloned.History = make([]order.StatusChange, len(value.History))
	copy(cloned.History, value.History)

	return cloned
}
