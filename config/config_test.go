package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

const minimalValidTOML = `
[application]
name = "ycms"
instance = "www.archivenine.com"
environment = "production"

[server]
socket_path = "/var/run/ycms/archivenine.sock"
public_origin = "https://www.archivenine.com"

[database]
host = "127.0.0.1"
port = 3306
name = "archivenine"
user = "ycms_user"
password = "super-secret-db-password"

[auth]
webauthn_rp_id = "archivenine.com"
webauthn_rp_name = "Archive Nine"
approved_origins = ["https://www.archivenine.com"]
`

func TestParseValidMinimalTOMLWithDefaults(t *testing.T) {
	cfg, err := Parse(strings.NewReader(minimalValidTOML))
	if err != nil {
		t.Fatalf("Parse failed on valid TOML: %v", err)
	}
	if cfg.Application.Name != "ycms" {
		t.Fatalf("got app name %q", cfg.Application.Name)
	}
	if cfg.Database.Foreground.MaxOpenConns != 25 || cfg.Database.Background.MaxOpenConns != 5 {
		t.Fatalf("unexpected default pools: fg=%d bg=%d", cfg.Database.Foreground.MaxOpenConns, cfg.Database.Background.MaxOpenConns)
	}
	if cfg.Background.LeaseDuration.Duration != 60*time.Second || cfg.Background.HeartbeatInterval.Duration != 15*time.Second {
		t.Fatalf("unexpected background defaults: %+v", cfg.Background)
	}
	if cfg.Database.Password.Raw() != "super-secret-db-password" {
		t.Fatalf("Secret.Raw() did not preserve raw value")
	}
}

func TestSecretRedactionAcrossAllSurfaces(t *testing.T) {
	cfg, err := Parse(strings.NewReader(minimalValidTOML))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if strings.Contains(fmt.Sprint(cfg.Database.Password), "super-secret-db-password") {
		t.Fatalf("fmt.Sprint leaked secret")
	}
	if strings.Contains(fmt.Sprintf("%#v", cfg.Database.Password), "super-secret-db-password") {
		t.Fatalf("GoString leaked secret")
	}
	rawJSON, err := cfg.RedactedJSON()
	if err != nil {
		t.Fatalf("RedactedJSON failed: %v", err)
	}
	if strings.Contains(string(rawJSON), "super-secret-db-password") {
		t.Fatalf("RedactedJSON leaked secret: %s", string(rawJSON))
	}
}

func TestParseRejectsUnknownKeysAndBadTypes(t *testing.T) {
	unknownKeyTOML := minimalValidTOML + "\n[server]\nunknown_option = true\n"
	_, err := Parse(strings.NewReader(unknownKeyTOML))
	if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for unknown key, got: %v", err)
	}

	badTypeTOML := strings.Replace(minimalValidTOML, "port = 3306", `port = "not-a-number"`, 1)
	_, err = Parse(strings.NewReader(badTypeTOML))
	if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for bad type, got: %v", err)
	}
}

func TestCrossFieldValidationInvariants(t *testing.T) {
	tests := []struct {
		name      string
		extraTOML string
		wantField string
	}{
		{
			name:      "contradictory database host and socket",
			extraTOML: "\n[database]\nsocket = \"/tmp/mariadb.sock\"\n",
			wantField: "database",
		},
		{
			name:      "idle exceeds open pool",
			extraTOML: "\n[database.foreground]\nmax_open_conns = 5\nmax_idle_conns = 10\n",
			wantField: "database.foreground.max_idle_conns",
		},
		{
			name:      "heartbeat too close to lease",
			extraTOML: "\n[background]\nlease_duration = \"30s\"\nheartbeat_interval = \"20s\"\n",
			wantField: "background.heartbeat_interval",
		},
		{
			name:      "cache hold ttl not greater than reduced ttl",
			extraTOML: "\n[cache]\nreduced_purge_ttl = \"60s\"\nhold_purge_ttl = \"60s\"\n",
			wantField: "cache.hold_purge_ttl",
		},
		{
			name:      "webauthn rp_id mismatch with approved origin",
			extraTOML: "\n[auth]\nwebauthn_rp_id = \"otherdomain.org\"\napproved_origins = [\"https://www.archivenine.com\"]\n",
			wantField: "auth.webauthn_rp_id",
		},
		{
			name:      "session idle exceeds lifetime",
			extraTOML: "\n[auth]\nsession_lifetime = \"1h\"\nsession_idle_timeout = \"2h\"\n",
			wantField: "auth.session_idle_timeout",
		},
		{
			name:      "enabled llm missing socket",
			extraTOML: "\n[llm]\nenabled = true\n",
			wantField: "llm.yllmd_socket_path",
		},
		{
			name:      "enabled messaging missing smtp host",
			extraTOML: "\n[messaging]\nenabled = true\n",
			wantField: "messaging.smtp.host",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Replace sections cleanly by appending or replacing in a fresh TOML doc.
			src := mergeTOMLForTest(minimalValidTOML, tc.extraTOML)
			_, err := Parse(strings.NewReader(src))
			if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
				t.Fatalf("expected CodeConfigInvalid, got: %v", err)
			}
			fields := yerrors.FieldsOf(err)
			found := false
			for _, f := range fields {
				if f.Field == tc.wantField {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected field error on %q, got fields: %+v", tc.wantField, fields)
			}
		})
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.toml")
	if err := os.WriteFile(path, []byte(minimalValidTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile failed: %v", err)
	}
	if cfg.Application.Name != "ycms" {
		t.Fatalf("unexpected app name: %q", cfg.Application.Name)
	}
}

// mergeTOMLForTest strips duplicate table headers when overriding sections in tests.
func mergeTOMLForTest(base, override string) string {
	// If override redefines [database] or [auth], inject its lines into that section.
	lines := strings.Split(strings.TrimSpace(override), "\n")
	header := strings.TrimSpace(lines[0])
	body := strings.Join(lines[1:], "\n")
	if idx := strings.Index(base, header); idx >= 0 {
		endHeader := idx + len(header)
		// Remove any keys redefined by body from base so TOML doesn't error on duplicate keys.
		for _, bl := range lines[1:] {
			parts := strings.SplitN(bl, "=", 2)
			if len(parts) == 2 {
				key := strings.TrimSpace(parts[0])
				baseLines := strings.Split(base, "\n")
				var filtered []string
				inSection := false
				for _, l := range baseLines {
					tr := strings.TrimSpace(l)
					if strings.HasPrefix(tr, "[") {
						inSection = (tr == header)
					}
					if inSection && strings.HasPrefix(tr, key+" ") || (inSection && strings.HasPrefix(tr, key+"=")) {
						continue
					}
					filtered = append(filtered, l)
				}
				base = strings.Join(filtered, "\n")
			}
		}
		idx = strings.Index(base, header)
		endHeader = idx + len(header)
		return base[:endHeader] + "\n" + body + base[endHeader:]
	}
	return base + "\n" + override
}
