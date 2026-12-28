// Package config implements strict typed TOML deployment configuration,
// compiled defaults, secret redaction, and static cross-field validation.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/pelletier/go-toml/v2"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
)

// Secret wraps sensitive string values (such as database or SMTP passwords) so
// they are always redacted in string formatting, JSON encoding, and diagnostics.
type Secret string

// Raw returns the underlying secret material for authorized connection builders only.
func (s Secret) Raw() string {
	return string(s)
}

// IsEmpty reports whether the secret has no value set.
func (s Secret) IsEmpty() bool {
	return len(s) == 0
}

// String always returns a redacted placeholder unless empty.
func (s Secret) String() string {
	if len(s) == 0 {
		return ""
	}
	return logging.RedactedValue
}

// GoString always returns a redacted placeholder unless empty.
func (s Secret) GoString() string {
	if len(s) == 0 {
		return `""`
	}
	return `"` + logging.RedactedValue + `"`
}

// MarshalText redacts the secret during text/TOML serialization.
func (s Secret) MarshalText() ([]byte, error) {
	if len(s) == 0 {
		return []byte(""), nil
	}
	return []byte(logging.RedactedValue), nil
}

// UnmarshalText loads the raw secret during TOML decoding.
func (s *Secret) UnmarshalText(text []byte) error {
	*s = Secret(text)
	return nil
}

// MarshalJSON redacts the secret during JSON serialization.
func (s Secret) MarshalJSON() ([]byte, error) {
	if len(s) == 0 {
		return json.Marshal("")
	}
	return json.Marshal(logging.RedactedValue)
}

// Duration parses standard Go duration strings (e.g. "5s", "30m", "24h") from TOML.
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalText(text []byte) error {
	parsed, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", string(text), err)
	}
	d.Duration = parsed
	return nil
}

func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.Duration.String()), nil
}

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.Duration.String())
}

// Config is the root strongly typed deployment configuration loaded from a single TOML file.
type Config struct {
	Application ApplicationConfig `toml:"application" json:"application"`
	Server      ServerConfig      `toml:"server" json:"server"`
	Database    DatabaseConfig    `toml:"database" json:"database"`
	Logging     LoggingConfig     `toml:"logging" json:"logging"`
	Cache       CacheConfig       `toml:"cache" json:"cache"`
	Background  BackgroundConfig  `toml:"background" json:"background"`
	Health      HealthConfig      `toml:"health" json:"health"`
	Auth        AuthConfig        `toml:"auth" json:"auth"`
	LLM         LLMConfig         `toml:"llm" json:"llm"`
	Messaging   MessagingConfig   `toml:"messaging" json:"messaging"`
	External    ExternalConfig    `toml:"external" json:"external"`
}

type ApplicationConfig struct {
	Name        string `toml:"name" json:"name"`
	Instance    string `toml:"instance" json:"instance"`
	Environment string `toml:"environment" json:"environment"`
}

type ServerConfig struct {
	SocketPath            string   `toml:"socket_path" json:"socket_path"`
	SocketMode            string   `toml:"socket_mode" json:"socket_mode"`
	PublicOrigin          string   `toml:"public_origin" json:"public_origin"`
	TrustedProxies        []string `toml:"trusted_proxies" json:"trusted_proxies"`
	ReadHeaderTimeout     Duration `toml:"read_header_timeout" json:"read_header_timeout"`
	ReadTimeout           Duration `toml:"read_timeout" json:"read_timeout"`
	WriteTimeout          Duration `toml:"write_timeout" json:"write_timeout"`
	MaxBodyBytes          int64    `toml:"max_body_bytes" json:"max_body_bytes"`
	ShutdownDrainDeadline Duration `toml:"shutdown_drain_deadline" json:"shutdown_drain_deadline"`
}

type PoolConfig struct {
	MaxOpenConns    int      `toml:"max_open_conns" json:"max_open_conns"`
	MaxIdleConns    int      `toml:"max_idle_conns" json:"max_idle_conns"`
	ConnMaxLifetime Duration `toml:"conn_max_lifetime" json:"conn_max_lifetime"`
	ConnMaxIdleTime Duration `toml:"conn_max_idle_time" json:"conn_max_idle_time"`
}

type DatabaseConfig struct {
	Host           string     `toml:"host" json:"host"`
	Port           int        `toml:"port" json:"port"`
	Socket         string     `toml:"socket" json:"socket"`
	Name           string     `toml:"name" json:"name"`
	User           string     `toml:"user" json:"user"`
	Password       Secret     `toml:"password" json:"password"`
	TLSMode        string     `toml:"tls_mode" json:"tls_mode"`
	ConnectTimeout Duration   `toml:"connect_timeout" json:"connect_timeout"`
	ReadTimeout    Duration   `toml:"read_timeout" json:"read_timeout"`
	WriteTimeout   Duration   `toml:"write_timeout" json:"write_timeout"`
	Foreground     PoolConfig `toml:"foreground" json:"foreground"`
	Background     PoolConfig `toml:"background" json:"background"`
}

type LoggingConfig struct {
	Level            string `toml:"level" json:"level"`
	Directory        string `toml:"directory" json:"directory"`
	Compression      string `toml:"compression" json:"compression"`
	MaxFileSizeBytes int64  `toml:"max_file_size_bytes" json:"max_file_size_bytes"`
	RetentionDays    int    `toml:"retention_days" json:"retention_days"`
}

type CacheConfig struct {
	Enabled            bool     `toml:"enabled" json:"enabled"`
	MaxEntries         int      `toml:"max_entries" json:"max_entries"`
	DefaultIdleTTL     Duration `toml:"default_idle_ttl" json:"default_idle_ttl"`
	DefaultAbsoluteTTL Duration `toml:"default_absolute_ttl" json:"default_absolute_ttl"`
	CleanupInterval    Duration `toml:"cleanup_interval" json:"cleanup_interval"`
	InitialPurgeMode   string   `toml:"initial_purge_mode" json:"initial_purge_mode"`
	ReducedPurgeTTL    Duration `toml:"reduced_purge_ttl" json:"reduced_purge_ttl"`
	HoldPurgeTTL       Duration `toml:"hold_purge_ttl" json:"hold_purge_ttl"`
}

type BackgroundConfig struct {
	PollInterval          Duration `toml:"poll_interval" json:"poll_interval"`
	LeaseDuration         Duration `toml:"lease_duration" json:"lease_duration"`
	HeartbeatInterval     Duration `toml:"heartbeat_interval" json:"heartbeat_interval"`
	ShutdownDrainDeadline Duration `toml:"shutdown_drain_deadline" json:"shutdown_drain_deadline"`
	CleanupBatchSize      int      `toml:"cleanup_batch_size" json:"cleanup_batch_size"`
}

type HealthConfig struct {
	PublicEnabled bool `toml:"public_enabled" json:"public_enabled"`
	DetailEnabled bool `toml:"detail_enabled" json:"detail_enabled"`
}

type AuthConfig struct {
	WebAuthnRPID       string   `toml:"webauthn_rp_id" json:"webauthn_rp_id"`
	WebAuthnRPName     string   `toml:"webauthn_rp_name" json:"webauthn_rp_name"`
	ApprovedOrigins    []string `toml:"approved_origins" json:"approved_origins"`
	SessionLifetime    Duration `toml:"session_lifetime" json:"session_lifetime"`
	SessionIdleTimeout Duration `toml:"session_idle_timeout" json:"session_idle_timeout"`
	RecentAuthWindow   Duration `toml:"recent_auth_window" json:"recent_auth_window"`
	SessionCookieName  string   `toml:"session_cookie_name" json:"session_cookie_name"`
}

type LLMConfig struct {
	Enabled                  bool     `toml:"enabled" json:"enabled"`
	YllmdSocketPath          string   `toml:"yllmd_socket_path" json:"yllmd_socket_path"`
	ConnectTimeout           Duration `toml:"connect_timeout" json:"connect_timeout"`
	RequestTimeout           Duration `toml:"request_timeout" json:"request_timeout"`
	CrashQuarantineThreshold int      `toml:"crash_quarantine_threshold" json:"crash_quarantine_threshold"`
	ContentRetentionDays     int      `toml:"content_retention_days" json:"content_retention_days"`
	CleanupBatchSize         int      `toml:"cleanup_batch_size" json:"cleanup_batch_size"`
}

type SMTPConfig struct {
	Host        string   `toml:"host" json:"host"`
	Port        int      `toml:"port" json:"port"`
	Username    string   `toml:"username" json:"username"`
	Password    Secret   `toml:"password" json:"password"`
	DefaultFrom string   `toml:"default_from" json:"default_from"`
	TLSMode     string   `toml:"tls_mode" json:"tls_mode"`
	Timeout     Duration `toml:"timeout" json:"timeout"`
}

type MessagingConfig struct {
	Enabled bool       `toml:"enabled" json:"enabled"`
	SMTP    SMTPConfig `toml:"smtp" json:"smtp"`
}

type ExternalConfig struct {
	ConnectTimeout          Duration `toml:"connect_timeout" json:"connect_timeout"`
	RequestTimeout          Duration `toml:"request_timeout" json:"request_timeout"`
	MaxResponseBytes        int64    `toml:"max_response_bytes" json:"max_response_bytes"`
	RetryBudgetRatio        float64  `toml:"retry_budget_ratio" json:"retry_budget_ratio"`
	CircuitBreakerThreshold int      `toml:"circuit_breaker_threshold" json:"circuit_breaker_threshold"`
	CircuitBreakerRecovery  Duration `toml:"circuit_breaker_recovery" json:"circuit_breaker_recovery"`
}

// Defaults returns a Config populated with safe compiled defaults.
func Defaults() Config {
	return Config{
		Application: ApplicationConfig{
			Environment: "production",
		},
		Server: ServerConfig{
			SocketMode:            "0660",
			ReadHeaderTimeout:     Duration{5 * time.Second},
			ReadTimeout:           Duration{30 * time.Second},
			WriteTimeout:          Duration{30 * time.Second},
			MaxBodyBytes:          10 << 20, // 10 MiB
			ShutdownDrainDeadline: Duration{15 * time.Second},
		},
		Database: DatabaseConfig{
			Port:           3306,
			TLSMode:        "preferred",
			ConnectTimeout: Duration{5 * time.Second},
			ReadTimeout:    Duration{30 * time.Second},
			WriteTimeout:   Duration{30 * time.Second},
			Foreground: PoolConfig{
				MaxOpenConns:    25,
				MaxIdleConns:    10,
				ConnMaxLifetime: Duration{30 * time.Minute},
				ConnMaxIdleTime: Duration{5 * time.Minute},
			},
			Background: PoolConfig{
				MaxOpenConns:    5,
				MaxIdleConns:    2,
				ConnMaxLifetime: Duration{30 * time.Minute},
				ConnMaxIdleTime: Duration{5 * time.Minute},
			},
		},
		Logging: LoggingConfig{
			Level:            "info",
			Compression:      string(logging.CompressionZstd),
			MaxFileSizeBytes: 100 << 20, // 100 MiB emergency rollover
			RetentionDays:    30,
		},
		Cache: CacheConfig{
			Enabled:            true,
			MaxEntries:         10000,
			DefaultIdleTTL:     Duration{5 * time.Minute},
			DefaultAbsoluteTTL: Duration{30 * time.Minute},
			CleanupInterval:    Duration{1 * time.Minute},
			InitialPurgeMode:   "normal",
			ReducedPurgeTTL:    Duration{30 * time.Second},
			HoldPurgeTTL:       Duration{5 * time.Minute},
		},
		Background: BackgroundConfig{
			PollInterval:          Duration{2 * time.Second},
			LeaseDuration:         Duration{60 * time.Second},
			HeartbeatInterval:     Duration{15 * time.Second},
			ShutdownDrainDeadline: Duration{30 * time.Second},
			CleanupBatchSize:      500,
		},
		Health: HealthConfig{
			PublicEnabled: true,
			DetailEnabled: false,
		},
		Auth: AuthConfig{
			SessionLifetime:    Duration{7 * 24 * time.Hour},
			SessionIdleTimeout: Duration{24 * time.Hour},
			RecentAuthWindow:   Duration{10 * time.Minute},
			SessionCookieName:  "__Host-yf_session",
		},
		LLM: LLMConfig{
			Enabled:                  false,
			ConnectTimeout:           Duration{5 * time.Second},
			RequestTimeout:           Duration{5 * time.Minute},
			CrashQuarantineThreshold: 3,
			ContentRetentionDays:     90,
			CleanupBatchSize:         200,
		},
		Messaging: MessagingConfig{
			Enabled: false,
			SMTP: SMTPConfig{
				Port:    587,
				TLSMode: "starttls",
				Timeout: Duration{15 * time.Second},
			},
		},
		External: ExternalConfig{
			ConnectTimeout:          Duration{5 * time.Second},
			RequestTimeout:          Duration{30 * time.Second},
			MaxResponseBytes:        10 << 20,
			RetryBudgetRatio:        0.2,
			CircuitBreakerThreshold: 5,
			CircuitBreakerRecovery:  Duration{30 * time.Second},
		},
	}
}

// LoadFile reads, strictly parses, and validates a TOML deployment configuration file.
func LoadFile(path string) (*Config, error) {
	if path == "" {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "configuration file path is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, "failed to read configuration file")
	}
	return Parse(bytes.NewReader(data))
}

// Parse strictly decodes TOML into Config with compiled defaults, rejecting unknown
// fields and running full static single-field and cross-field validation.
func Parse(r io.Reader) (*Config, error) {
	cfg := Defaults()
	dec := toml.NewDecoder(r)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&cfg); err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, "configuration TOML parsing failed: "+logging.RedactString(err.Error()))
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// RedactedJSON marshals the configuration to JSON with all Secret fields redacted.
func (c *Config) RedactedJSON() ([]byte, error) {
	return json.MarshalIndent(c, "", "  ")
}
