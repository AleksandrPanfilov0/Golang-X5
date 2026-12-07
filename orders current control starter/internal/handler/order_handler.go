package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"example.com/order-service/internal/order"
	"github.com/go-chi/chi/v5"
)

type healthResponse struct {
	Status string `json:"status" example:"ok"`
}

// @Summary      Проверка сервиса
// @Description  Проверяет что сервис работает
// @Tags         health
// @Produce      json
// @Success      200  {object}  healthResponse
// @Failure      500  {object}  errorResponse
// @Router       /health [get]
func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
}

// @Summary      Создать заказ
// @Description  Проверяет позиции, считает сумму и создаёт заказ
// @Tags         orders
// @Accept       json
// @Produce      json
// @Param        input  body      order.CreateOrderInput  true  "Позиции заказа"
// @Success      201    {object}  order.Order
// @Header       201    {string}  Location  "Ссылка на заказ"
// @Failure      400    {object}  errorResponse
// @Failure      500    {object}  errorResponse
// @Router       /api/v1/orders [post]
func (h *Handler) createOrder(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	var input order.CreateOrderInput
	if err := decodeJSON(r, &input); err != nil {
		fail(w, http.StatusBadRequest, "некорректный json", "INVALID_JSON")
		return
	}

	created, err := h.service.Create(r.Context(), input)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	w.Header().Set("Location", fmt.Sprintf("/api/v1/orders/%d", created.ID))
	writeJSON(w, http.StatusCreated, orderWithUTC(created))
}

// @Summary      Список заказов
// @Description  Возвращает все заказы по порядку создания
// @Tags         orders
// @Produce      json
// @Success      200  {array}   order.Order
// @Failure      500  {object}  errorResponse
// @Router       /api/v1/orders [get]
func (h *Handler) listOrders(w http.ResponseWriter, r *http.Request) {
	orders, err := h.service.List(r.Context())
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}
	out := make([]order.Order, len(orders))
	for i, o := range orders {
		out[i] = orderWithUTC(o)
	}

	writeJSON(w, http.StatusOK, out)
}

// @Summary      Получить заказ
// @Description  Возвращает заказ по id
// @Tags         orders
// @Produce      json
// @Param        id   path      int  true  "ID заказа"
// @Success      200  {object}  order.Order
// @Failure      400  {object}  errorResponse
// @Failure      404  {object}  errorResponse
// @Failure      500  {object}  errorResponse
// @Router       /api/v1/orders/{id} [get]
func (h *Handler) getOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := parseOrderID(w, r)
	if !ok {
		return
	}

	found, err := h.service.GetByID(r.Context(), id)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, orderWithUTC(found))
}

// @Summary      Сменить статус заказа
// @Description  Обновляет статус заказа и пишет в историю
// @Tags         orders
// @Accept       json
// @Produce      json
// @Param        id     path      int                      true  "ID заказа"
// @Param        input  body      order.UpdateStatusInput  true  "Новый статус"
// @Success      200    {object}  order.Order
// @Failure      400    {object}  errorResponse
// @Failure      404    {object}  errorResponse
// @Failure      409    {object}  errorResponse
// @Failure      500    {object}  errorResponse
// @Router       /api/v1/orders/{id}/status [patch]
func (h *Handler) updateOrderStatus(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	id, ok := parseOrderID(w, r)
	if !ok {
		return
	}

	var input order.UpdateStatusInput
	if err := decodeJSON(r, &input); err != nil {
		fail(w, http.StatusBadRequest, "некорректный json", "INVALID_JSON")
		return
	}

	updated, err := h.service.UpdateStatus(r.Context(), id, input.Status)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, orderWithUTC(updated))
}

// @Summary      История статусов
// @Description  Возвращает историю смены статусов заказа
// @Tags         orders
// @Produce      json
// @Param        id   path      int  true  "ID заказа"
// @Success      200  {array}   order.StatusChange
// @Failure      400  {object}  errorResponse
// @Failure      404  {object}  errorResponse
// @Failure      500  {object}  errorResponse
// @Router       /api/v1/orders/{id}/history [get]
func (h *Handler) getOrderHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := parseOrderID(w, r)
	if !ok {
		return
	}

	history, err := h.service.History(r.Context(), id)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}
	out := make([]order.StatusChange, len(history))
	for i, item := range history {
		item.ChangedAt = item.ChangedAt.UTC()
		out[i] = item
	}

	writeJSON(w, http.StatusOK, out)
}

// парсим id из url, должен быть больше нуля
func parseOrderID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "неверный id заказа", "INVALID_ORDER_ID")
		return 0, false
	}

	return id, true
}

// декодируем json и проверяем что после него нет лишнего мусора
func decodeJSON(r *http.Request, dst any) error {
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		return err
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("в теле должен быть один json")
		}
		return err
	}

	return nil
}

// задаём utc только при отдаче времени наружу клиенту
func orderWithUTC(o order.Order) order.Order {
	o.CreatedAt = o.CreatedAt.UTC()
	return o
}

// переводим ошибки сервиса в понятные http-коды
func (h *Handler) handleServiceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, order.ErrInvalidOrder):
		fail(w, http.StatusBadRequest, err.Error(), "INVALID_ORDER")
	case errors.Is(err, order.ErrInvalidStatus):
		fail(w, http.StatusBadRequest, "неверный статус заказа", "INVALID_STATUS")
	case errors.Is(err, order.ErrOrderNotFound):
		fail(w, http.StatusNotFound, "заказ не найден", "ORDER_NOT_FOUND")
	case errors.Is(err, order.ErrInvalidStatusTransition):
		fail(w, http.StatusConflict, "нельзя сменить статус", "INVALID_STATUS_TRANSITION")
	default:
		if h.logger != nil {
			h.logger.Error("ошибка сервиса",
				slog.String("request_id", requestIDFromContext(r.Context())),
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.String("error", err.Error()),
			)
		}
		fail(w, http.StatusInternalServerError, "внутренняя ошибка сервера", "INTERNAL_ERROR")
	}
}
