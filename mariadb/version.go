package mariadb

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// Version represents a parsed MariaDB semantic release version.
type Version struct {
	Major int
	Minor int
	Patch int
	Raw   string
}

// String returns the canonical major.minor.patch representation.
func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// AtLeast reports whether v >= min.
func (v Version) AtLeast(min Version) bool {
	if v.Major != min.Major {
		return v.Major > min.Major
	}
	if v.Minor != min.Minor {
		return v.Minor > min.Minor
	}
	return v.Patch >= min.Patch
}

// MinSupportedVersion is the default minimum MariaDB release baseline matching
// the FreeBSD ports supported MariaDB release policy.
var MinSupportedVersion = Version{Major: 11, Minor: 4, Patch: 0}

// ParseMariaDBVersion parses MariaDB's SELECT VERSION() string and rejects
// non-MariaDB servers (such as MySQL).
func ParseMariaDBVersion(raw string) (Version, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(strings.ToLower(trimmed), "mariadb") {
		return Version{}, yerrors.New(yerrors.CodeUnsupportedDB, fmt.Sprintf("unsupported database server %q: MariaDB is required", trimmed))
	}
	base := trimmed
	if idx := strings.IndexByte(base, '-'); idx >= 0 {
		base = base[:idx]
	}
	parts := strings.Split(base, ".")
	if len(parts) < 2 {
		return Version{}, yerrors.New(yerrors.CodeUnsupportedDB, fmt.Sprintf("unparseable MariaDB version string %q", trimmed))
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return Version{}, yerrors.New(yerrors.CodeUnsupportedDB, fmt.Sprintf("invalid MariaDB major version in %q", trimmed))
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return Version{}, yerrors.New(yerrors.CodeUnsupportedDB, fmt.Sprintf("invalid MariaDB minor version in %q", trimmed))
	}
	patch := 0
	if len(parts) >= 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil {
			return Version{}, yerrors.New(yerrors.CodeUnsupportedDB, fmt.Sprintf("invalid MariaDB patch version in %q", trimmed))
		}
	}
	return Version{Major: major, Minor: minor, Patch: patch, Raw: trimmed}, nil
}

// ServerInfo summarizes verified MariaDB release and capability checks.
type ServerInfo struct {
	Version          Version
	InnoDBSupport    string
	HasAdvisoryLocks bool
	HasSkipLocked    bool
}

// VerifyCompatibility verifies without mutating schema that db is a supported
// MariaDB release >= minVersion with InnoDB, advisory locks, and FOR UPDATE SKIP LOCKED.
func VerifyCompatibility(ctx context.Context, db *sql.DB, minVersion Version) (ServerInfo, error) {
	if db == nil {
		return ServerInfo{}, yerrors.New(yerrors.CodeDatabase, "database connection is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if minVersion.Major == 0 {
		minVersion = MinSupportedVersion
	}

	var rawVersion string
	if err := db.QueryRowContext(ctx, `SELECT VERSION()`).Scan(&rawVersion); err != nil {
		return ServerInfo{}, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to query MariaDB server version")
	}
	ver, err := ParseMariaDBVersion(rawVersion)
	if err != nil {
		return ServerInfo{}, err
	}
	if !ver.AtLeast(minVersion) {
		return ServerInfo{}, yerrors.New(
			yerrors.CodeUnsupportedDB,
			fmt.Sprintf("MariaDB %s is below minimum required version %s", ver.String(), minVersion.String()),
		)
	}

	// Verify InnoDB storage engine availability.
	var support string
	if err := db.QueryRowContext(ctx, `SELECT SUPPORT FROM information_schema.ENGINES WHERE ENGINE = 'InnoDB'`).Scan(&support); err != nil {
		return ServerInfo{}, yerrors.Wrap(err, yerrors.CodeUnsupportedDB, "failed to verify InnoDB storage engine")
	}
	upperSupport := strings.ToUpper(strings.TrimSpace(support))
	if upperSupport != "YES" && upperSupport != "DEFAULT" {
		return ServerInfo{}, yerrors.New(yerrors.CodeUnsupportedDB, fmt.Sprintf("InnoDB storage engine is not enabled (status=%s)", support))
	}

	// Verify advisory lock capability on a dedicated connection without mutating schema.
	conn, err := db.Conn(ctx)
	if err != nil {
		return ServerInfo{}, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to obtain connection for capability probe")
	}
	defer conn.Close()

	const probeLock = "yframework_capability_probe"
	var gotLock sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0)`, probeLock).Scan(&gotLock); err != nil || !gotLock.Valid {
		return ServerInfo{}, yerrors.Wrap(err, yerrors.CodeUnsupportedDB, "MariaDB advisory lock capability check failed")
	}
	if gotLock.Int64 == 1 {
		var rel sql.NullInt64
		_ = conn.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, probeLock).Scan(&rel)
	}

	// Verify FOR UPDATE SKIP LOCKED syntax/capability without mutating schema.
	rows, err := conn.QueryContext(ctx, `SELECT 1 FROM (SELECT 1 AS x) AS probe LIMIT 0 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return ServerInfo{}, yerrors.Wrap(err, yerrors.CodeUnsupportedDB, "MariaDB does not support FOR UPDATE SKIP LOCKED")
	}
	_ = rows.Close()

	return ServerInfo{
		Version:          ver,
		InnoDBSupport:    upperSupport,
		HasAdvisoryLocks: true,
		HasSkipLocked:    true,
	}, nil
}
