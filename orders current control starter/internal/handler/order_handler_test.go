package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/memory"
	"example.com/order-service/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

type failingService struct {
	err error
}

func (f failingService) Create(_ context.Context, _ order.CreateOrderInput) (order.Order, error) {
	return order.Order{}, f.err
}

func (f failingService) GetByID(_ context.Context, _ int64) (order.Order, error) {
	return order.Order{}, f.err
}

func (f failingService) List(_ context.Context) ([]order.Order, error) {
	return nil, f.err
}

func (f failingService) UpdateStatus(_ context.Context, _ int64, _ order.Status) (order.Order, error) {
	return order.Order{}, f.err
}

func (f failingService) History(_ context.Context, _ int64) ([]order.StatusChange, error) {
	return nil, f.err
}

type panicService struct {
	failingService
}

func (p panicService) List(_ context.Context) ([]order.Order, error) {
	panic("тестовая паника")
}

func newTestRouter(buf *bytes.Buffer) http.Handler {
	logger := slog.New(slog.NewJSONHandler(buf, nil))
	repo := memory.NewOrderRepository()
	return handler.NewRouter(service.NewOrderService(repo), logger)
}

func TestAPI_AllRoutesAndLogging(t *testing.T) {
	var logBuf bytes.Buffer
	router := newTestRouter(&logBuf)

	//GET /health
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	reqID := rec.Header().Get("X-Request-ID")
	_, err := uuid.Parse(reqID)
	require.NoError(t, err)

	var health map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &health))
	require.Equal(t, "ok", health["status"])

	var logEntry map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logEntry))
	require.Equal(t, http.MethodGet, logEntry["method"])
	require.Equal(t, "/health", logEntry["path"])
	require.Equal(t, float64(http.StatusOK), logEntry["status"])
	require.Equal(t, reqID, logEntry["request_id"])
	require.Contains(t, logEntry, "duration")

	req = httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "[]", strings.TrimSpace(rec.Body.String()))

	//POST /api/v1/orders
	req = httptest.NewRequest(http.MethodPost, "/api/v1/orders", strings.NewReader(`{"items":[{"name":"Keyboard","quantity":2,"price":500000}]}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Equal(t, "/api/v1/orders/1", rec.Header().Get("Location"))
	var created order.Order
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.Equal(t, int64(1), created.ID)
	require.Equal(t, int64(1000000), created.TotalPrice)
	require.Equal(t, order.StatusNew, created.Status)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var list []order.Order
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 1)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/orders/1", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/orders/1/status", strings.NewReader(`{"status":"processing"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/orders/1/status", strings.NewReader(`{"status":"completed"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/orders/1/history", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var history []order.StatusChange
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &history))
	require.Len(t, history, 3)
	require.Equal(t, order.StatusNew, history[0].Status)
	require.Equal(t, order.StatusProcessing, history[1].Status)
	require.Equal(t, order.StatusCompleted, history[2].Status)

	req = httptest.NewRequest(http.MethodGet, "/swagger/doc.json", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/swagger", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMovedPermanently, rec.Code)
}

func TestAPI_ErrorScenariosAndRecovery(t *testing.T) {
	var logBuf bytes.Buffer
	router := newTestRouter(&logBuf)

	//создаём заказ id=1 и переводим в completed
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/orders", strings.NewReader(`{"items":[{"name":"Mouse","quantity":1,"price":1000}]}`)))
	require.Equal(t, http.StatusCreated, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/v1/orders/1/status", strings.NewReader(`{"status":"processing"}`)))
	require.Equal(t, http.StatusOK, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/v1/orders/1/status", strings.NewReader(`{"status":"completed"}`)))
	require.Equal(t, http.StatusOK, rec.Code)

	cases := []struct {
		name       string
		method     string
		target     string
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "битый json при создании", method: http.MethodPost, target: "/api/v1/orders", body: `{"items":`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_JSON"},
		{name: "лишние данные после json", method: http.MethodPost, target: "/api/v1/orders", body: `{"items":[]} {"extra":1}`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_JSON"},
		{name: "пустые позиции при создании", method: http.MethodPost, target: "/api/v1/orders", body: `{"items":[]}`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_ORDER"},
		{name: "переполнение int64 при создании", method: http.MethodPost, target: "/api/v1/orders", body: `{"items":[{"name":"Keyboard","quantity":2,"price":9223372036854775807}]}`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_ORDER"},
		{name: "нечисловой id", method: http.MethodGet, target: "/api/v1/orders/abc", wantStatus: http.StatusBadRequest, wantCode: "INVALID_ORDER_ID"},
		{name: "нулевой id", method: http.MethodGet, target: "/api/v1/orders/0", wantStatus: http.StatusBadRequest, wantCode: "INVALID_ORDER_ID"},
		{name: "заказ не найден", method: http.MethodGet, target: "/api/v1/orders/999", wantStatus: http.StatusNotFound, wantCode: "ORDER_NOT_FOUND"},
		{name: "битый json при смене статуса", method: http.MethodPatch, target: "/api/v1/orders/1/status", body: `{`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_JSON"},
		{name: "невалидный id при смене статуса", method: http.MethodPatch, target: "/api/v1/orders/0/status", body: `{"status":"processing"}`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_ORDER_ID"},
		{name: "невалидный статус", method: http.MethodPatch, target: "/api/v1/orders/1/status", body: `{"status":"shipped"}`, wantStatus: http.StatusBadRequest, wantCode: "INVALID_STATUS"},
		{name: "запрещённый переход из completed", method: http.MethodPatch, target: "/api/v1/orders/1/status", body: `{"status":"cancelled"}`, wantStatus: http.StatusConflict, wantCode: "INVALID_STATUS_TRANSITION"},
		{name: "невалидный id в истории", method: http.MethodGet, target: "/api/v1/orders/abc/history", wantStatus: http.StatusBadRequest, wantCode: "INVALID_ORDER_ID"},
		{name: "история несуществующего заказа", method: http.MethodGet, target: "/api/v1/orders/999/history", wantStatus: http.StatusNotFound, wantCode: "ORDER_NOT_FOUND"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, tc.wantStatus, rec.Code)
			var body apiError
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, tc.wantCode, body.Code)
			require.NotEmpty(t, body.Error)
		})
	}

	t.Run("внутренняя ошибка не утекает наружу", func(t *testing.T) {
		var buf bytes.Buffer
		r := handler.NewRouter(failingService{err: errors.New("secret pg password")}, slog.New(slog.NewJSONHandler(&buf, nil)))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "secret pg password")
		var body apiError
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, "INTERNAL_ERROR", body.Code)
	})

	t.Run("recovery перехватывает панику", func(t *testing.T) {
		var buf bytes.Buffer
		r := handler.NewRouter(panicService{}, slog.New(slog.NewJSONHandler(&buf, nil)))
		rec := httptest.NewRecorder()
		require.NotPanics(t, func() {
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))
		})

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		var body apiError
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, "INTERNAL_ERROR", body.Code)
		require.Contains(t, buf.String(), "поймали панику")
	})
}

func TestAPI_ConcurrentStatusTransition(t *testing.T) {
	var logBuf bytes.Buffer
	router := newTestRouter(&logBuf)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/orders", strings.NewReader(`{"items":[{"name":"Keyboard","quantity":1,"price":500000}]}`)))
	require.Equal(t, http.StatusCreated, rec.Code)

	for _, payloads := range [][]string{
		{`{"status":"processing"}`, `{"status":"processing"}`},
		{`{"status":"completed"}`, `{"status":"cancelled"}`},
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

				r := httptest.NewRecorder()
				router.ServeHTTP(r, httptest.NewRequest(http.MethodPatch, "/api/v1/orders/1/status", strings.NewReader(payloads[idx%len(payloads)])))
				switch r.Code {
				case http.StatusOK:
					okCount.Add(1)
				case http.StatusConflict:
					conflictCount.Add(1)
				default:
					t.Errorf("неожиданный статус: %d", r.Code)
				}
			}(i)
		}

		close(start)
		wg.Wait()

		require.Equal(t, int32(1), okCount.Load())
		require.Equal(t, int32(workers-1), conflictCount.Load())
	}
}
