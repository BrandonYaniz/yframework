package config

import (
	"net/url"
	"strconv"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/validation"
)

// Validate performs deterministic static single-field and cross-field validation
// on deployment configuration before any database connection or mutation occurs.
func (c *Config) Validate() error {
	v := validation.New()

	// [application]
	v.Required("application.name", c.Application.Name)
	if c.Application.Name != "" {
		v.Identifier("application.name", c.Application.Name)
	}
	if c.Application.Environment != "" {
		validation.OneOf(v, "application.environment", c.Application.Environment, "development", "test", "staging", "production")
	}

	// [server]
	v.Required("server.socket_path", c.Server.SocketPath)
	if c.Server.SocketMode != "" {
		if _, err := strconv.ParseUint(c.Server.SocketMode, 8, 32); err != nil {
			v.Add("server.socket_mode", "invalid_mode", "must be a valid octal file mode (e.g. 0660)")
		}
	}
	v.Required("server.public_origin", c.Server.PublicOrigin)
	if c.Server.PublicOrigin != "" {
		v.Origin("server.public_origin", c.Server.PublicOrigin)
	}
	v.PositiveDuration("server.read_header_timeout", c.Server.ReadHeaderTimeout.Duration)
	v.PositiveDuration("server.read_timeout", c.Server.ReadTimeout.Duration)
	v.PositiveDuration("server.write_timeout", c.Server.WriteTimeout.Duration)
	v.PositiveDuration("server.shutdown_drain_deadline", c.Server.ShutdownDrainDeadline.Duration)
	if c.Server.MaxBodyBytes <= 0 {
		v.Add("server.max_body_bytes", "must_be_positive", "max_body_bytes must be greater than zero")
	}

	// [database]
	hasHost := strings.TrimSpace(c.Database.Host) != ""
	hasSocket := strings.TrimSpace(c.Database.Socket) != ""
	switch {
	case hasHost && hasSocket:
		v.Add("database", "contradictory_connection_mode", "cannot configure both database.host and database.socket")
	case !hasHost && !hasSocket:
		v.Add("database", "missing_connection_mode", "must configure either database.host or database.socket")
	case hasHost:
		v.IntRange("database.port", c.Database.Port, 1, 65535)
	}
	v.Required("database.name", c.Database.Name)
	v.Required("database.user", c.Database.User)
	validation.OneOf(v, "database.tls_mode", c.Database.TLSMode, "disable", "preferred", "require", "verify-ca", "verify-full")
	if hasSocket && c.Database.TLSMode != "disable" && c.Database.TLSMode != "preferred" {
		v.Add("database.tls_mode", "invalid_socket_tls_mode", "unix socket connections support tls_mode 'disable' or 'preferred'")
	}
	v.PositiveDuration("database.connect_timeout", c.Database.ConnectTimeout.Duration)
	v.PositiveDuration("database.read_timeout", c.Database.ReadTimeout.Duration)
	v.PositiveDuration("database.write_timeout", c.Database.WriteTimeout.Duration)
	validatePool(v, "database.foreground", c.Database.Foreground, 1000)
	validatePool(v, "database.background", c.Database.Background, 64)

	// [logging]
	if _, err := logging.ParseLevel(c.Logging.Level); err != nil {
		v.Add("logging.level", "invalid_choice", "must be one of debug, info, warn, error")
	}
	validation.OneOf(v, "logging.compression", c.Logging.Compression, "zstd", "gzip", "none")
	v.NonNegativeInt("logging.retention_days", c.Logging.RetentionDays)
	if c.Logging.MaxFileSizeBytes < 0 {
		v.Add("logging.max_file_size_bytes", "must_be_non_negative", "max_file_size_bytes must be non-negative")
	}

	// [cache]
	v.NonNegativeInt("cache.max_entries", c.Cache.MaxEntries)
	v.PositiveDuration("cache.default_idle_ttl", c.Cache.DefaultIdleTTL.Duration)
	v.PositiveDuration("cache.default_absolute_ttl", c.Cache.DefaultAbsoluteTTL.Duration)
	if c.Cache.DefaultIdleTTL.Duration > c.Cache.DefaultAbsoluteTTL.Duration {
		v.Add("cache.default_idle_ttl", "exceeds_absolute_ttl", "default_idle_ttl cannot exceed default_absolute_ttl")
	}
	v.PositiveDuration("cache.cleanup_interval", c.Cache.CleanupInterval.Duration)
	validation.OneOf(v, "cache.initial_purge_mode", c.Cache.InitialPurgeMode, "normal", "reduced", "hold")
	v.NonNegativeDuration("cache.reduced_purge_ttl", c.Cache.ReducedPurgeTTL.Duration)
	v.PositiveDuration("cache.hold_purge_ttl", c.Cache.HoldPurgeTTL.Duration)
	if c.Cache.HoldPurgeTTL.Duration <= c.Cache.ReducedPurgeTTL.Duration {
		v.Add("cache.hold_purge_ttl", "must_exceed_reduced_ttl", "hold_purge_ttl must be strictly greater than reduced_purge_ttl")
	}

	// [background]
	v.PositiveDuration("background.poll_interval", c.Background.PollInterval.Duration)
	v.PositiveDuration("background.lease_duration", c.Background.LeaseDuration.Duration)
	v.PositiveDuration("background.heartbeat_interval", c.Background.HeartbeatInterval.Duration)
	if c.Background.HeartbeatInterval.Duration > 0 && c.Background.LeaseDuration.Duration > 0 &&
		c.Background.HeartbeatInterval.Duration*2 > c.Background.LeaseDuration.Duration {
		v.Add("background.heartbeat_interval", "unsafe_heartbeat_ratio", "heartbeat_interval must be at most half of lease_duration so leases renew safely")
	}
	v.PositiveDuration("background.shutdown_drain_deadline", c.Background.ShutdownDrainDeadline.Duration)
	v.PositiveInt("background.cleanup_batch_size", c.Background.CleanupBatchSize)

	// [auth]
	v.PositiveDuration("auth.session_lifetime", c.Auth.SessionLifetime.Duration)
	v.PositiveDuration("auth.session_idle_timeout", c.Auth.SessionIdleTimeout.Duration)
	if c.Auth.SessionIdleTimeout.Duration > c.Auth.SessionLifetime.Duration {
		v.Add("auth.session_idle_timeout", "exceeds_session_lifetime", "session_idle_timeout cannot exceed session_lifetime")
	}
	v.PositiveDuration("auth.recent_auth_window", c.Auth.RecentAuthWindow.Duration)
	if c.Auth.RecentAuthWindow.Duration > c.Auth.SessionLifetime.Duration {
		v.Add("auth.recent_auth_window", "exceeds_session_lifetime", "recent_auth_window cannot exceed session_lifetime")
	}
	v.Required("auth.session_cookie_name", c.Auth.SessionCookieName)
	for i, orig := range c.Auth.ApprovedOrigins {
		v.Origin("auth.approved_origins["+strconv.Itoa(i)+"]", orig)
	}
	if c.Auth.WebAuthnRPID != "" {
		rpID := strings.ToLower(strings.TrimSpace(c.Auth.WebAuthnRPID))
		origins := c.Auth.ApprovedOrigins
		if len(origins) == 0 && c.Server.PublicOrigin != "" {
			origins = []string{c.Server.PublicOrigin}
		}
		for _, orig := range origins {
			if !originMatchesRPID(orig, rpID) {
				v.Add("auth.webauthn_rp_id", "origin_rpid_mismatch", "approved origin host must equal or be a subdomain of webauthn_rp_id")
			}
		}
	}

	// [llm]
	if c.LLM.Enabled {
		v.Required("llm.yllmd_socket_path", c.LLM.YllmdSocketPath)
		v.PositiveDuration("llm.connect_timeout", c.LLM.ConnectTimeout.Duration)
		v.PositiveDuration("llm.request_timeout", c.LLM.RequestTimeout.Duration)
		v.PositiveInt("llm.crash_quarantine_threshold", c.LLM.CrashQuarantineThreshold)
		v.PositiveInt("llm.content_retention_days", c.LLM.ContentRetentionDays)
		v.PositiveInt("llm.cleanup_batch_size", c.LLM.CleanupBatchSize)
	}

	// [messaging]
	if c.Messaging.Enabled {
		v.Required("messaging.smtp.host", c.Messaging.SMTP.Host)
		v.IntRange("messaging.smtp.port", c.Messaging.SMTP.Port, 1, 65535)
		v.Required("messaging.smtp.default_from", c.Messaging.SMTP.DefaultFrom)
		v.Email("messaging.smtp.default_from", c.Messaging.SMTP.DefaultFrom)
		validation.OneOf(v, "messaging.smtp.tls_mode", c.Messaging.SMTP.TLSMode, "starttls", "implicit")
		v.PositiveDuration("messaging.smtp.timeout", c.Messaging.SMTP.Timeout.Duration)
	}

	// [external]
	v.PositiveDuration("external.connect_timeout", c.External.ConnectTimeout.Duration)
	v.PositiveDuration("external.request_timeout", c.External.RequestTimeout.Duration)
	if c.External.MaxResponseBytes <= 0 {
		v.Add("external.max_response_bytes", "must_be_positive", "max_response_bytes must be greater than zero")
	}
	if c.External.RetryBudgetRatio < 0 || c.External.RetryBudgetRatio > 1 {
		v.Add("external.retry_budget_ratio", "out_of_range", "retry_budget_ratio must be between 0 and 1")
	}
	v.PositiveInt("external.circuit_breaker_threshold", c.External.CircuitBreakerThreshold)
	v.PositiveDuration("external.circuit_breaker_recovery", c.External.CircuitBreakerRecovery.Duration)

	return v.ErrWithCode(yerrors.CodeConfigInvalid, "configuration validation failed")
}

func validatePool(v *validation.Collector, prefix string, p PoolConfig, maxUpper int) {
	v.PositiveInt(prefix+".max_open_conns", p.MaxOpenConns)
	v.NonNegativeInt(prefix+".max_idle_conns", p.MaxIdleConns)
	if p.MaxIdleConns > p.MaxOpenConns {
		v.Add(prefix+".max_idle_conns", "exceeds_max_open", "max_idle_conns cannot exceed max_open_conns")
	}
	if p.MaxOpenConns > maxUpper {
		v.Add(prefix+".max_open_conns", "exceeds_bound", "max_open_conns exceeds maximum allowed capacity")
	}
	v.NonNegativeDuration(prefix+".conn_max_lifetime", p.ConnMaxLifetime.Duration)
	v.NonNegativeDuration(prefix+".conn_max_idle_time", p.ConnMaxIdleTime.Duration)
}

func originMatchesRPID(origin, rpID string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == rpID || strings.HasSuffix(host, "."+rpID)
}
