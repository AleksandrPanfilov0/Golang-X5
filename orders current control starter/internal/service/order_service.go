package service

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"example.com/order-service/internal/order"
)

// куда из какого статуса можно перейти
var allowedTransitions = map[order.Status]map[order.Status]struct{}{
	order.StatusNew:        {order.StatusProcessing: {}, order.StatusCancelled: {}},
	order.StatusProcessing: {order.StatusCompleted: {}, order.StatusCancelled: {}},
}

type OrderService struct {
	repository order.Repository
}

func NewOrderService(repository order.Repository) *OrderService {
	return &OrderService{repository: repository}
}

// проверяем позиции, считаем сумму создаём новый заказ
func (s *OrderService) Create(ctx context.Context, input order.CreateOrderInput) (order.Order, error) {
	if len(input.Items) == 0 {
		return order.Order{}, fmt.Errorf("в заказе нет позиций: %w", order.ErrInvalidOrder)
	}

	var totalPrice int64
	items := make([]order.Item, len(input.Items))
	for i, item := range input.Items {
		if strings.TrimSpace(item.Name) == "" {
			return order.Order{}, fmt.Errorf("пустое название товара: %w", order.ErrInvalidOrder)
		}
		if item.Quantity <= 0 {
			return order.Order{}, fmt.Errorf("количество должно быть больше нуля: %w", order.ErrInvalidOrder)
		}
		if item.Price <= 0 {
			return order.Order{}, fmt.Errorf("цена должна быть больше нуля: %w", order.ErrInvalidOrder)
		}
		if item.Price > math.MaxInt64/int64(item.Quantity) {
			return order.Order{}, fmt.Errorf("переполнение стоимости товара: %w", order.ErrInvalidOrder)
		}
		itemTotal := item.Price * int64(item.Quantity)
		if totalPrice > math.MaxInt64-itemTotal {
			return order.Order{}, fmt.Errorf("переполнение суммы заказа: %w", order.ErrInvalidOrder)
		}
		totalPrice += itemTotal
		items[i] = item
	}

	createdAt := time.Now()
	value := order.Order{
		Items:      items,
		TotalPrice: totalPrice,
		Status:     order.StatusNew,
		CreatedAt:  createdAt,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: createdAt}},
	}

	created, err := s.repository.Create(ctx, value)
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось создать заказ: %w", err)
	}

	return created, nil
}

// достаём заказ по id
func (s *OrderService) GetByID(ctx context.Context, id int64) (order.Order, error) {
	found, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось найти заказ: %w", err)
	}

	return found, nil
}

func (s *OrderService) List(ctx context.Context) ([]order.Order, error) {
	orders, err := s.repository.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить список заказов: %w", err)
	}
	if orders == nil {
		return make([]order.Order, 0), nil
	}

	return orders, nil
}

// проверяем переход статуса
func (s *OrderService) UpdateStatus(ctx context.Context, id int64, status order.Status) (order.Order, error) {
	if !isValidStatus(status) {
		return order.Order{}, fmt.Errorf("неизвестный статус %q: %w", status, order.ErrInvalidStatus)
	}

	existing, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось найти заказ: %w", err)
	}

	if !isAllowedTransition(existing.Status, status) {
		return order.Order{}, fmt.Errorf("нельзя сменить статус с %q на %q: %w", existing.Status, status, order.ErrInvalidStatusTransition)
	}

	history := make([]order.StatusChange, len(existing.History), len(existing.History)+1)
	copy(history, existing.History)
	history = append(history, order.StatusChange{Status: status, ChangedAt: time.Now()})

	existing.Status = status
	existing.History = history

	updated, err := s.repository.Update(ctx, existing)
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось обновить статус: %w", err)
	}

	return updated, nil
}

// отдаём историю статусов по порядку времени
func (s *OrderService) History(ctx context.Context, id int64) ([]order.StatusChange, error) {
	existing, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("не удалось получить историю: %w", err)
	}

	history := make([]order.StatusChange, len(existing.History))
	copy(history, existing.History)
	sort.SliceStable(history, func(i, j int) bool {
		return history[i].ChangedAt.Before(history[j].ChangedAt)
	})

	return history, nil
}

func isValidStatus(status order.Status) bool {
	switch status {
	case order.StatusNew, order.StatusProcessing, order.StatusCompleted, order.StatusCancelled:
		return true
	default:
		return false
	}
}

func isAllowedTransition(from, to order.Status) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	_, allowed := targets[to]
	return allowed
}
