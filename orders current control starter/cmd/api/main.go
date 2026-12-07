package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"github.com/joho/godotenv"
)

// @title        Order Service API
// @version      1.0
// @description  REST API for managing orders
// @BasePath     /
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	_ = godotenv.Load()

	migrateDir := flag.String("migrate", "", "направление миграции: up или down")
	flag.Parse()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		logger.Error("не задана переменная DATABASE_URL")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := postgres.Open(ctx, dsn)
	if err != nil {
		logger.Error("не удалось подключиться к бд", slog.String("error", err.Error()))
		os.Exit(1)
	}

	if *migrateDir != "" {
		if err := postgres.Migrate(ctx, db, *migrateDir); err != nil {
			_ = db.Close()
			logger.Error("ошибка миграции", slog.String("error", err.Error()))
			os.Exit(1)
		}
		_ = db.Close()
		logger.Info("миграции выполнены", slog.String("direction", *migrateDir))
		return
	}

	repository := postgres.NewOrderRepository(db)
	orderService := service.NewOrderService(repository)
	router := handler.NewRouter(orderService, logger)

	address := envOrDefault("HTTP_ADDR", ":8080")
	logger.Info("запускаем сервер", slog.String("address", address))

	server := &http.Server{
		Addr:    address,
		Handler: router,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		_ = db.Close()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("сервер остановился", slog.String("error", err.Error()))
			os.Exit(1)
		}
	case <-ctx.Done():
		stop()
		logger.Info("останавливаем сервер")

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("ошибка остановки сервера", slog.String("error", err.Error()))
		}
		if err := db.Close(); err != nil {
			logger.Error("ошибка закрытия бд", slog.String("error", err.Error()))
		}
		logger.Info("сервер остановлен")
	}
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
