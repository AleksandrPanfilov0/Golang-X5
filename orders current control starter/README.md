# Текущий контроль № 1: backend-сервис заказов

финальная версия сервиса заказов на go с хранением данных в postgresql, миграциями и graceful shutdown

## Цель

Разработать первый рабочий прототип backend-сервиса заказов: от предметной модели и бизнес-логики до HTTP REST API, документации и модульных тестов.

На этом этапе данные хранятся в памяти приложения. PostgreSQL, миграции, JWT, Docker, интеграционные и API-тесты будут добавлены после изучения соответствующих тем.

## стек

- go 1.22
- `github.com/go-chi/chi/v5`: роутер для http
- `log/slog`: json-логи
- `github.com/google/uuid`: генерация `request_id`
- `github.com/swaggo/http-swagger` и `swag`: документация swagger
- `github.com/stretchr/testify`: проверки в тестах
- `github.com/jackc/pgx/v5`: драйвер postgresql
- `github.com/pressly/goose/v3`: миграции схемы бд
- `github.com/joho/godotenv`: загрузка настроек из `.env`

## Модель данных

### Позиция заказа

```json
{
  "name": "Keyboard",
  "quantity": 1,
  "price": 500000
}
```

`price` хранится целым числом в минимальных денежных единицах, например в копейках.

### Заказ

Заказ содержит:

- уникальный идентификатор;
- непустой список позиций;
- рассчитанную итоговую стоимость;
- текущий статус;
- дату создания;
- историю статусов.

### Статусы и переходы

Допустимые статусы:

- `new`;
- `processing`;
- `completed`;
- `cancelled`.

Новый заказ автоматически получает статус `new`. Допустимы только переходы:

- `new → processing`;
- `new → cancelled`;
- `processing → completed`;
- `processing → cancelled`.

Статусы `completed` и `cancelled` являются конечными.

попытка перевести заказ в тот же самый статус или уйти из конечного возвращает `409 Conflict`.

## Валидация

При создании заказа необходимо проверить:

- наличие хотя бы одной позиции;
- непустое название каждого товара;
- `quantity > 0`;
- `price > 0`.

Итоговая стоимость рассчитывается как сумма `price × quantity` по всем позициям.

## Обязательные эндпоинты

| Метод | Путь | Назначение | Успешный код |
|---|---|---|---:|
| GET | `/health` | Проверка доступности сервиса | 200 |
| POST | `/api/v1/orders` | Создание заказа | 201 |
| GET | `/api/v1/orders` | Получение списка заказов | 200 |
| GET | `/api/v1/orders/{id}` | Получение заказа | 200 |
| PATCH | `/api/v1/orders/{id}/status` | Изменение статуса | 200 |
| GET | `/api/v1/orders/{id}/history` | Получение истории статусов | 200 |

при создании заказа еще возвращается заголовок `Location` со ссылкой на созданный заказ.

Пример создания заказа:

```json
{
  "items": [
    {
      "name": "Keyboard",
      "quantity": 1,
      "price": 500000
    }
  ]
}
```

Пример изменения статуса:

```json
{
  "status": "processing"
}
```

## Ошибки и HTTP-коды

| Ситуация | Код | код в JSON |
|---|---|---|
| Некорректный JSON или невалидные данные | 400 Bad Request | `INVALID_JSON`, `INVALID_ORDER_ID`, `INVALID_ORDER`, `INVALID_STATUS` |
| Заказ не найден | 404 Not Found | `ORDER_NOT_FOUND` |
| Недопустимый переход статуса | 409 Conflict | `INVALID_STATUS_TRANSITION` |
| Неожиданная внутренняя ошибка | 500 Internal Server Error | `INTERNAL_ERROR` |

Единый формат ответа:

```json
{
  "error": "status transition is not allowed",
  "code": "INVALID_STATUS_TRANSITION"
}
```

Внутренние детали ошибок не должны возвращаться клиенту. Для определения причины используйте `errors.Is` и при необходимости `errors.As`.

## Архитектура

```text
HTTP request → handler → service → repository → postgresql
```

- `handler` читает HTTP-запрос, валидирует его формат, вызывает сервис и преобразует результат в HTTP-ответ;
- `service` содержит бизнес правила и не зависит от конкретного хранилища;
- `repository` хранит и возвращает данные;
- зависимости передаются через конструкторы и интерфейсы.

в основной конфигурации используется postgresql-репозиторий из `internal/repository/postgres` с транзакциями на создание заказа и смену статуса. in-memory репозиторий в `internal/repository/memory` с `sync.RWMutex` и копированием данных тоже сохранён и работает.

структура проекта:

```text
cmd/api/main.go
internal/order/
internal/service/
internal/repository/memory/
internal/repository/postgres/
internal/handler/
migrations/
docs/
```

## бд, миграции и graceful shutdown

схема базы данных описана в `migrations/00001_init.sql` в формате goose с таблицами `orders`, `order_items` и `order_status_history`, внешними ключами, `CHECK`-ограничениями и индексами.

накатить и откатить миграции можно командами:

```bash
go run ./cmd/api -migrate=up
go run ./cmd/api -migrate=down
```

либо через `make migrate-up` и `make migrate-down`.

при старте сервис проверяет соединение с бд через `Ping`, а при получении сигнала `SIGINT` или `SIGTERM` перестаёт принимать новые запросы, дожидается завершения текущих через `http.Server.Shutdown` с таймаутом и закрывает пул соединений с postgresql.

## Логирование и middleware

Для каждого HTTP-запроса структурированный лог должен содержать:

- `method`;
- `path`;
- `status`;
- `duration`;
- `request_id`.

Recovery middleware должен перехватывать панику, записывать её в лог и возвращать безопасный JSON-ответ с кодом 500, не завершая работу сервера.

для `request_id` на каждый запрос генерируется случайный uuid, и он же улетает клиенту в заголовке `X-Request-ID`.

## Swagger

Все обязательные эндпоинты описаны в Swagger: параметры, тела запросов, успешные ответы, ошибки и HTTP-коды. Swagger UI открывается после запуска приложения.

перегенерировать файлы в `docs/` можно командой:

```bash
swag init -g cmd/api/main.go -o docs
```

сам swagger ui после запуска лежит на `http://localhost:8080/swagger/index.html`.

## Модульные тесты

в `internal/service/order_service_test.go` написаны table-driven тесты на `testing` и `testify/require` с подменой репозитория через интерфейс `order.Repository`.

проверяем:

1. успешное создание заказа;
2. заказ без позиций;
3. пустое название товара;
4. нулевые и отрицательные `quantity` и `price`;
5. расчёт итоговой стоимости;
6. получение существующего и отсутствующего заказа;
7. получение списка заказов;
8. допустимые переходы статусов;
9. недопустимые переходы;
10. запрет изменения конечного статуса;
11. добавление записей в историю;
12. хронологический порядок истории.

покрытие пакета `service` получилось 100%.

дополнительно есть два набора тестов:

- api-тесты в `internal/handler/order_handler_test.go`, проверяют все 6 маршрутов, json-ответы, коды ошибок и панику;
- интеграционные тесты в `internal/repository/postgres/order_repository_test.go`, проверяют миграции, круд, историю, откат транзакции и `ErrOrderNotFound`. для них нужна переменная `TEST_DATABASE_URL`, без неё они пропускаются через `t.Skip`.

## Запуск

Требования: Go 1.22 или выше, PostgreSQL и Git.

перед первым запуском скопируй `.env.example` в `.env`, пропиши там свои строки подключения `DATABASE_URL` и `TEST_DATABASE_URL`, накати миграции и запусти сервер:

```bash
cp .env.example .env
go mod tidy
go run ./cmd/api -migrate=up
go run ./cmd/api
```

по умолчанию сервер слушает `:8080`, но порт можно поменять через переменную `HTTP_ADDR`.

Проверка health endpoint:

```bash
curl http://localhost:8080/health
```

примеры `curl` для остальных ручек:

```bash
curl -i -X POST http://localhost:8080/api/v1/orders \
  -H "Content-Type: application/json" \
  -d '{"items":[{"name":"Keyboard","quantity":1,"price":500000}]}'

curl -i http://localhost:8080/api/v1/orders
curl -i http://localhost:8080/api/v1/orders/1

curl -i -X PATCH http://localhost:8080/api/v1/orders/1/status \
  -H "Content-Type: application/json" \
  -d '{"status":"processing"}'

curl -i http://localhost:8080/api/v1/orders/1/history
```

Команды контроля:

```bash
gofmt -w .
go test ./...
go test -race ./...
go test ./internal/service/... -cover
go vet ./...
go build ./...
```

запуск интеграционных тестов на реальной бд в powershell:

```powershell
$env:TEST_DATABASE_URL="postgres://postgres:пароль@127.0.0.1:5432/orders_test?sslmode=disable"
go test -v ./internal/repository/postgres/...
```

на винде флаг `-race` без установленного `gcc` и включённого `cgo` не запустится, так что если его нет, спокойно работают обычные тесты `go test ./...`, а `-race` можно прогнать через wsl или на linux.

---
Использование ии: при оформлении этого readme местами помогала Gemini (Hydrogen 4), а также помогала разбираться в ошибках во время написания кода.

