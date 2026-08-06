package mysql

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config MySQL 连接配置（.env / 环境变量）。
type Config struct {
	Host            string
	Port            int
	User            string
	Password        string
	DBName          string
	Charset         string
	ShowSQL         bool
	LogLevel        int
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime  time.Duration
	ConnMaxIdleTime time.Duration
}

func ConfigFromEnv() Config {
	port := 3306
	if v := strings.TrimSpace(os.Getenv("MYSQL_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			port = n
		}
	}
	logLevel := 2
	if v := strings.TrimSpace(os.Getenv("MYSQL_LOG_LEVEL")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			logLevel = n
		}
	}
	// 默认按单实例 20~50 上限收紧，避免多副本叠加打满 MySQL max_connections。
	maxOpen := 25
	if v := strings.TrimSpace(os.Getenv("MYSQL_MAX_OPEN_CONNS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxOpen = n
		}
	}
	maxIdle := 10
	if v := strings.TrimSpace(os.Getenv("MYSQL_MAX_IDLE_CONNS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxIdle = n
		}
	}
	if maxIdle > maxOpen {
		maxIdle = maxOpen
	}
	connMaxLifetime := 30 * time.Minute
	if v := strings.TrimSpace(os.Getenv("MYSQL_CONN_MAX_LIFETIME")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			connMaxLifetime = d
		}
	}
	connMaxIdleTime := 10 * time.Minute
	if v := strings.TrimSpace(os.Getenv("MYSQL_CONN_MAX_IDLE_TIME")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			connMaxIdleTime = d
		}
	}
	charset := strings.TrimSpace(os.Getenv("MYSQL_CHARSET"))
	if charset == "" {
		charset = "utf8mb4"
	}
	return Config{
		Host:            strings.TrimSpace(os.Getenv("MYSQL_HOST")),
		Port:            port,
		User:            strings.TrimSpace(os.Getenv("MYSQL_USER")),
		Password:        os.Getenv("MYSQL_PASSWORD"),
		DBName:          strings.TrimSpace(os.Getenv("MYSQL_DATABASE")),
		Charset:         charset,
		ShowSQL:         strings.EqualFold(os.Getenv("MYSQL_SHOW_SQL"), "true"),
		LogLevel:        logLevel,
		MaxOpenConns:    maxOpen,
		MaxIdleConns:    maxIdle,
		ConnMaxLifetime:  connMaxLifetime,
		ConnMaxIdleTime: connMaxIdleTime,
	}
}

func (c Config) Enabled() bool {
	return c.Host != "" && c.DBName != ""
}

func (c Config) DSN() string {
	return c.User + ":" + c.Password + "@tcp(" + c.Host + ":" + strconv.Itoa(c.Port) + ")/" + c.DBName +
		"?charset=" + c.Charset + "&parseTime=True&loc=Local&timeout=5s&readTimeout=10s&writeTimeout=10s"
}
