package config

import (
	"os"
	"strings"
)

type Config struct {
	Addr           string
	BackendHost    string
	BackendPort    string
	Version        string
	Environment    string
	DatabasePath   string
	FrontendOrigin string
	CookieName     string
	SessionHours   int
	CookieSecure   bool
	LoginLimit     int
	LoginWindowSec int
}

func Load() Config {
	secure := strings.TrimSpace(os.Getenv("COOKIE_SECURE"))
	return Config{
		BackendHost:    envString("BACKEND_HOST", ""),
		BackendPort:    envString("BACKEND_PORT", ""),
		Version:        envString("APP_VERSION", "1.0.1"),
		Environment:    envString("APP_ENV", "development"),
		DatabasePath:   envString("DATABASE_PATH", "./data/qq-pet.db"),
		FrontendOrigin: envString("FRONTEND_ORIGIN", "http://localhost:5173"),
		CookieName:     envString("COOKIE_NAME", "qq_pet_session"),
		SessionHours:   168,
		CookieSecure:   secure == "1" || strings.EqualFold(secure, "true"),
		LoginLimit:     10,
		LoginWindowSec: 300,
	}
}

func envString(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
