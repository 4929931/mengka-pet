package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/autopk"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/server"
	"qq-pet/backend/internal/taskgroups"
)

// logLevelFromEnv 读取 LOG_LEVEL 环境变量（debug/info/warn/error，默认 info）。
func logLevelFromEnv() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LOG_LEVEL"))) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func main() {
	cfg := config.Load()
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevelFromEnv()}))

	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		logger.Error("database initialization failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	walCtx, stopWALWatch := context.WithCancel(context.Background())
	defer stopWALWatch()
	go db.WatchWAL(walCtx, logger)

	if err := database.Migrate(db); err != nil {
		logger.Error("database migration failed", "error", err)
		os.Exit(1)
	}
	reader := bufio.NewReader(os.Stdin)
	if err := loadOrInitializeAddress(db, &cfg, reader); err != nil {
		logger.Error("configuration loading failed", "error", err)
		os.Exit(1)
	}
	if err := loadOrInitializeAdmin(db, reader); err != nil {
		logger.Error("admin initialization failed", "error", err)
		os.Exit(1)
	}

	mokantManager, err := mokant.NewManager(db, cfg, logger)
	if err != nil {
		logger.Error("mokant node initialization failed", "error", err)
		os.Exit(1)
	}
	mokantManager.Start(context.Background())
	mokantClient := mokant.NewManagerClient(cfg, logger, mokantManager)

	autoControlScheduler := autocontrol.NewScheduler(db, mokantClient, logger)
	groups := taskgroups.New(context.Background(), taskgroups.Options{Observe: func(sample taskgroups.Sample) {
		late := sample.StartedAt.Sub(sample.DueAt)
		if sample.Panicked || (sample.Group == taskgroups.Core && (late > time.Second || sample.FinishedAt.Sub(sample.StartedAt) > time.Second)) {
			resource := sample.Resources
			fields := []any{"binding_id", sample.BindingID, "kind", sample.Kind,
				"group", sample.Group, "due_to_callback_ms", max(late, 0).Milliseconds(),
				"callback_ms", sample.FinishedAt.Sub(sample.StartedAt).Milliseconds(), "panicked", sample.Panicked}
			fields = append(fields, "db_call_count", resource.DBCalls, "db_call_ms", resource.DBCall.Milliseconds(),
				"db_helper_phase_ms", resource.DBPhase.Milliseconds(), "state_gate_wait_ms", resource.StateGateWait.Milliseconds(),
				"shared_read_wait_ms", resource.SharedReadWait.Milliseconds(), "class_admission_ms", resource.ClassAdmission.Milliseconds(),
				"physical_slot_wait_ms", resource.PhysicalSlotWait.Milliseconds(), "prepare_write_lock_ms", resource.PrepareAndWriteLock.Milliseconds(),
				"write_ms", resource.Write.Milliseconds(), "after_write_to_result_ms", resource.ReplyWait.Milliseconds())
			if sample.Panicked {
				fields = append(fields, "stack", sample.Stack)
			}
			logger.Warn("task group execution sample", fields...)
		}
	}})
	defer groups.Stop()
	autoControlScheduler.UseTaskGroups(groups)
	autoControlScheduler.Start(context.Background())
	autoPKScheduler := autopk.NewScheduler(db, mokantClient, logger)
	autoPKScheduler.UseTaskGroups(groups)
	autoPKScheduler.Start(context.Background())
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.NewRouter(db, cfg, logger, mokantManager, autoControlScheduler, autoPKScheduler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		logger.Info("server started", "addr", cfg.Addr, "version", cfg.Version)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server stopped unexpectedly", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	autoPKScheduler.Stop()
	autoControlScheduler.Stop()
	groups.Stop()
	mokantManager.Stop()
	if err := httpServer.Shutdown(ctx); err != nil {
		logger.Error("server shutdown failed", "error", err)
	}
}

func loadOrInitializeAddress(db database.Store, cfg *config.Config, reader *bufio.Reader) error {
	var address string
	err := db.QueryRow("SELECT setting_value FROM system_settings WHERE setting_key = 'app_addr'").Scan(&address)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	address = strings.TrimSpace(address)
	host, port := cfg.BackendHost, cfg.BackendPort
	fromAppAddr := false
	if host == "" && port == "" {
		if configured := strings.TrimSpace(os.Getenv("APP_ADDR")); configured != "" {
			fromAppAddr = true
			host, port, err = net.SplitHostPort(configured)
			if err != nil {
				return fmt.Errorf("APP_ADDR: %w", err)
			}
		}
	}
	if host == "" && port == "" {
		if address != "" {
			cfg.Addr = address
			return nil
		}
		port, err = readValue(reader, "请输入服务端口号: ")
		if err != nil {
			return err
		}
	} else {
		savedHost, savedPort, _ := net.SplitHostPort(address)
		if host == "" && !fromAppAddr {
			host = savedHost
			if host == "" {
				host = "127.0.0.1"
			}
		}
		if port == "" {
			port = savedPort
			if port == "" {
				port = "2345"
			}
		}
	}
	if host != "" && net.ParseIP(host) == nil && host != "localhost" {
		return errors.New("BACKEND_HOST 须为 IP 地址或 localhost")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("服务端口号必须是 1-65535 之间的数字")
	}
	cfg.Addr = net.JoinHostPort(host, strconv.Itoa(n))
	// 环境变量在本次进程中优先，不覆盖已有实例保存的监听地址。
	if address == "" {
		_, err = db.Exec(`INSERT INTO system_settings (setting_key, setting_value)
			VALUES ('app_addr', ?) ON CONFLICT(setting_key) DO UPDATE SET setting_value=excluded.setting_value`, cfg.Addr)
	}
	return err
}

func loadOrInitializeAdmin(db database.Store, reader *bufio.Reader) error {
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin'").Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	// 只在首次初始化时读取凭据，避免把明文密码保存在长期使用的 Config 中。
	username := strings.TrimSpace(os.Getenv("ADMIN_USERNAME"))
	password := os.Getenv("ADMIN_PASSWORD")
	if username == "" && password == "" {
		var err error
		username, err = readValue(reader, "请输入管理员用户: ")
		if err != nil {
			return err
		}
		password, err = readValue(reader, "请输入管理员密码: ")
		if err != nil {
			return err
		}
	} else if strings.TrimSpace(password) == "" {
		return errors.New("首次启动请设置 ADMIN_PASSWORD")
	} else if username == "" {
		username = "admin"
	}
	return auth.EnsureAdmin(db, username, password)
}

func readValue(reader *bufio.Reader, prompt string) (string, error) {
	fmt.Print(prompt)
	value, err := reader.ReadString('\n')
	if err != nil && len(value) == 0 {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("输入内容不能为空")
	}
	return value, nil
}
