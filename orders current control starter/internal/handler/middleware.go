package handler

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
)

type contextKey string

const requestIDContextKey contextKey = "request_id"

type responseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.wroteHeader {
		return
	}
	rw.status = code
	rw.wroteHeader = true
	rw.ResponseWriter.WriteHeader(code)
}

func requestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDContextKey).(string)
	return id
}

// генерим рандомный uuid для request_id, пишем в заголовок и логируем запрос
func requestLoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			requestID := uuid.NewString()

			w.Header().Set("X-Request-ID", requestID)
			r = r.WithContext(context.WithValue(r.Context(), requestIDContextKey, requestID))
			rw := &responseWriter{ResponseWriter: w, status: http.StatusOK}

			defer func() {
				logger.Info("запрос",
					slog.String("method", r.Method), slog.String("path", r.URL.Path),
					slog.Int("status", rw.status), slog.Duration("duration", time.Since(start)),
					slog.String("request_id", requestID),
				)
			}()

			next.ServeHTTP(rw, r)
		})
	}
}

// ловим панику чтобы сервер не упал, пишем в лог и отдаём 500
func recoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if value := recover(); value != nil {
					logger.Error("поймали панику",
						slog.String("request_id", requestIDFromContext(r.Context())),
						slog.String("method", r.Method), slog.String("path", r.URL.Path),
						slog.Any("panic", value),
					)
					fail(w, http.StatusInternalServerError, "внутренняя ошибка сервера", "INTERNAL_ERROR")
				}
			}()

			next.ServeHTTP(w, r)
		})
	}
}
