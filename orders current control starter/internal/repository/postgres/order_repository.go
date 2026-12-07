package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/migrations"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// пул соединений с postgres и проверяем пингом
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть бд: %w", err)
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("нет связи с бд: %w", err)
	}

	return db, nil
}

// накатываем или откатываем sql миграции
func Migrate(ctx context.Context, db *sql.DB, direction string) error {
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("ошибка диалекта goose: %w", err)
	}

	switch direction {
	case "up":
		return goose.UpContext(ctx, db, ".")
	case "down":
		return goose.DownContext(ctx, db, ".")
	default:
		return fmt.Errorf("неизвестное направление миграции: %s", direction)
	}
}

// репо заказов поверх postgresql
type OrderRepository struct {
	db *sql.DB
}

func NewOrderRepository(db *sql.DB) *OrderRepository {
	return &OrderRepository{db: db}
}

// сохраняем заказ, позиции и первую запись истории
func (r *OrderRepository) Create(ctx context.Context, value order.Order) (order.Order, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось начать транзакцию: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	created := cloneOrder(value)
	err = tx.QueryRowContext(
		ctx,
		`INSERT INTO orders (total_price, status, created_at) VALUES ($1, $2, $3) RETURNING id, created_at`,
		created.TotalPrice, string(created.Status), created.CreatedAt,
	).Scan(&created.ID, &created.CreatedAt)
	if err != nil {
		return order.Order{}, fmt.Errorf("ошибка вставки заказа: %w", err)
	}

	for _, item := range created.Items {
		_, err = tx.ExecContext(
			ctx,
			`INSERT INTO order_items (order_id, name, quantity, price) VALUES ($1, $2, $3, $4)`,
			created.ID, item.Name, item.Quantity, item.Price,
		)
		if err != nil {
			return order.Order{}, fmt.Errorf("ошибка вставки позиции: %w", err)
		}
	}

	for i, h := range created.History {
		err = tx.QueryRowContext(
			ctx,
			`INSERT INTO order_status_history (order_id, status, changed_at) VALUES ($1, $2, $3) RETURNING changed_at`,
			created.ID, string(h.Status), h.ChangedAt,
		).Scan(&created.History[i].ChangedAt)
		if err != nil {
			return order.Order{}, fmt.Errorf("ошибка вставки истории: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return order.Order{}, fmt.Errorf("ошибка коммита заказа: %w", err)
	}

	return created, nil
}

// достаём заказ по id вместе с позициями и историей
func (r *OrderRepository) GetByID(ctx context.Context, id int64) (order.Order, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось начать транзакцию чтения: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var o order.Order
	var status string
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, total_price, status, created_at FROM orders WHERE id = $1`,
		id,
	).Scan(&o.ID, &o.TotalPrice, &status, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return order.Order{}, order.ErrOrderNotFound
	}
	if err != nil {
		return order.Order{}, fmt.Errorf("ошибка чтения заказа: %w", err)
	}
	o.Status = order.Status(status)

	items, err := loadItemsTx(ctx, tx, id)
	if err != nil {
		return order.Order{}, err
	}
	history, err := loadHistoryTx(ctx, tx, id)
	if err != nil {
		return order.Order{}, err
	}
	if err := tx.Commit(); err != nil {
		return order.Order{}, fmt.Errorf("ошибка завершения чтения заказа: %w", err)
	}
	o.Items = items
	o.History = history

	return o, nil
}

// отдаём все заказы в порядке создания
func (r *OrderRepository) List(ctx context.Context) ([]order.Order, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("не удалось начать транзакцию списка: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT id, total_price, status, created_at FROM orders ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("ошибка списка заказов: %w", err)
	}
	defer rows.Close()

	orders := make([]order.Order, 0)
	indexByID := make(map[int64]int)
	for rows.Next() {
		var o order.Order
		var status string
		if err := rows.Scan(&o.ID, &o.TotalPrice, &status, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("ошибка сканирования заказа: %w", err)
		}
		o.Status = order.Status(status)
		o.Items = make([]order.Item, 0)
		o.History = make([]order.StatusChange, 0)
		indexByID[o.ID] = len(orders)
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ошибка чтения списка заказов: %w", err)
	}
	if len(orders) == 0 {
		return orders, nil
	}

	itemRows, err := tx.QueryContext(ctx, `SELECT order_id, name, quantity, price FROM order_items ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения позиций заказов: %w", err)
	}
	defer itemRows.Close()

	for itemRows.Next() {
		var orderID int64
		var item order.Item
		if err := itemRows.Scan(&orderID, &item.Name, &item.Quantity, &item.Price); err != nil {
			return nil, fmt.Errorf("ошибка сканирования позиции: %w", err)
		}
		if idx, ok := indexByID[orderID]; ok {
			orders[idx].Items = append(orders[idx].Items, item)
		}
	}
	if err := itemRows.Err(); err != nil {
		return nil, fmt.Errorf("ошибка итерации позиций: %w", err)
	}

	histRows, err := tx.QueryContext(ctx, `SELECT order_id, status, changed_at FROM order_status_history ORDER BY changed_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения истории заказов: %w", err)
	}
	defer histRows.Close()

	for histRows.Next() {
		var orderID int64
		var st string
		var changedAt time.Time
		if err := histRows.Scan(&orderID, &st, &changedAt); err != nil {
			return nil, fmt.Errorf("ошибка сканирования истории: %w", err)
		}
		if idx, ok := indexByID[orderID]; ok {
			orders[idx].History = append(orders[idx].History, order.StatusChange{
				Status:    order.Status(st),
				ChangedAt: changedAt,
			})
		}
	}
	if err := histRows.Err(); err != nil {
		return nil, fmt.Errorf("ошибка итерации истории: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ошибка завершения списка заказов: %w", err)
	}

	return orders, nil
}

// блокируем строку заказа, сверяем прошлый статус и обновляем в одной транзакции
func (r *OrderRepository) Update(ctx context.Context, value order.Order) (order.Order, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return order.Order{}, fmt.Errorf("не удалось начать транзакцию: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var currentStatus string
	err = tx.QueryRowContext(ctx, `SELECT status FROM orders WHERE id = $1 FOR UPDATE`, value.ID).Scan(&currentStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return order.Order{}, order.ErrOrderNotFound
	}
	if err != nil {
		return order.Order{}, fmt.Errorf("ошибка блокировки заказа: %w", err)
	}

	var existingCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM order_status_history WHERE order_id = $1`, value.ID).Scan(&existingCount); err != nil {
		return order.Order{}, fmt.Errorf("ошибка подсчёта истории: %w", err)
	}

	if len(value.History) >= 2 {
		expectedPrev := value.History[len(value.History)-2].Status
		if currentStatus != string(expectedPrev) || existingCount != len(value.History)-1 {
			return order.Order{}, order.ErrInvalidStatusTransition
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE orders SET status = $1 WHERE id = $2`, string(value.Status), value.ID); err != nil {
		return order.Order{}, fmt.Errorf("ошибка обновления заказа: %w", err)
	}

	updated := cloneOrder(value)
	for i := existingCount; i < len(updated.History); i++ {
		h := updated.History[i]
		err = tx.QueryRowContext(
			ctx,
			`INSERT INTO order_status_history (order_id, status, changed_at) VALUES ($1, $2, $3) RETURNING changed_at`,
			updated.ID, string(h.Status), h.ChangedAt,
		).Scan(&updated.History[i].ChangedAt)
		if err != nil {
			return order.Order{}, fmt.Errorf("ошибка вставки истории: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return order.Order{}, fmt.Errorf("ошибка коммита обновления: %w", err)
	}

	return updated, nil
}

func loadItemsTx(ctx context.Context, tx *sql.Tx, orderID int64) ([]order.Item, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, quantity, price FROM order_items WHERE order_id = $1 ORDER BY id ASC`, orderID)
	if err != nil {
		return nil, fmt.Errorf("ошибка загрузки позиций: %w", err)
	}
	defer rows.Close()

	items := make([]order.Item, 0)
	for rows.Next() {
		var item order.Item
		if err := rows.Scan(&item.Name, &item.Quantity, &item.Price); err != nil {
			return nil, fmt.Errorf("ошибка сканирования позиции: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ошибка чтения позиций: %w", err)
	}
	return items, nil
}

func loadHistoryTx(ctx context.Context, tx *sql.Tx, orderID int64) ([]order.StatusChange, error) {
	rows, err := tx.QueryContext(ctx, `SELECT status, changed_at FROM order_status_history WHERE order_id = $1 ORDER BY changed_at ASC, id ASC`, orderID)
	if err != nil {
		return nil, fmt.Errorf("ошибка загрузки истории: %w", err)
	}
	defer rows.Close()

	history := make([]order.StatusChange, 0)
	for rows.Next() {
		var st string
		var changedAt time.Time
		if err := rows.Scan(&st, &changedAt); err != nil {
			return nil, fmt.Errorf("ошибка сканирования истории: %w", err)
		}
		history = append(history, order.StatusChange{
			Status:    order.Status(st),
			ChangedAt: changedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ошибка чтения истории: %w", err)
	}
	return history, nil
}

func cloneOrder(value order.Order) order.Order {
	cloned := value
	cloned.Items = make([]order.Item, len(value.Items))
	copy(cloned.Items, value.Items)
	cloned.History = make([]order.StatusChange, len(value.History))
	copy(cloned.History, value.History)
	return cloned
}
