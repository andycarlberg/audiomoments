package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/andycarlberg/audiomoments/internal/config"
)

func clearEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"SUBSONIC_URL",
		"SUBSONIC_USER",
		"SUBSONIC_PASSWORD",
		"AUDIOMUSE_URL",
		"AUDIOMUSE_API_TOKEN",
		"STATION_BANK_PATH",
		"TIMEZONE",
	}
	for _, k := range keys {
		t.Setenv(k, "")
	}
}

func TestLoad_FromEnv_Valid(t *testing.T) {
	clearEnv(t)
	t.Setenv("SUBSONIC_URL", "  http://localhost:4533/  ")
	t.Setenv("SUBSONIC_USER", "  admin  ")
	t.Setenv("SUBSONIC_PASSWORD", "secret123")
	t.Setenv("AUDIOMUSE_URL", "  http://localhost:8000/  ")
	t.Setenv("AUDIOMUSE_API_TOKEN", "  test-api-token  ")
	t.Setenv("STATION_BANK_PATH", "  /custom/stations  ")
	t.Setenv("TIMEZONE", "  America/Chicago  ")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.SubsonicURL != "http://localhost:4533" {
		t.Errorf("expected SubsonicURL 'http://localhost:4533', got %q", cfg.SubsonicURL)
	}
	if cfg.SubsonicUser != "admin" {
		t.Errorf("expected SubsonicUser 'admin', got %q", cfg.SubsonicUser)
	}
	if cfg.SubsonicPassword != "secret123" {
		t.Errorf("expected SubsonicPassword 'secret123', got %q", cfg.SubsonicPassword)
	}
	if cfg.AudioMuseURL != "http://localhost:8000" {
		t.Errorf("expected AudioMuseURL 'http://localhost:8000', got %q", cfg.AudioMuseURL)
	}
	if cfg.AudioMuseAPIToken != "test-api-token" {
		t.Errorf("expected AudioMuseAPIToken 'test-api-token', got %q", cfg.AudioMuseAPIToken)
	}
	if cfg.StationBankPath != "/custom/stations" {
		t.Errorf("expected StationBankPath '/custom/stations', got %q", cfg.StationBankPath)
	}
	if cfg.Timezone != "America/Chicago" {
		t.Errorf("expected Timezone 'America/Chicago', got %q", cfg.Timezone)
	}
	if cfg.Location == nil || cfg.Location.String() != "America/Chicago" {
		t.Errorf("expected Location 'America/Chicago', got %v", cfg.Location)
	}
}

func TestLoad_Defaults(t *testing.T) {
	tests := []struct {
		name              string
		audioMuseURL      string
		audioMuseAPIToken string
		stationBankPath   string
		timezone          string
	}{
		{
			name:              "unset optional fields",
			audioMuseURL:      "",
			audioMuseAPIToken: "",
			stationBankPath:   "",
			timezone:          "",
		},
		{
			name:              "whitespace optional fields",
			audioMuseURL:      "   ",
			audioMuseAPIToken: "   ",
			stationBankPath:   "   ",
			timezone:          "   ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("SUBSONIC_URL", "https://music.example.com")
			t.Setenv("SUBSONIC_USER", "user")
			t.Setenv("SUBSONIC_PASSWORD", "pass")
			t.Setenv("AUDIOMUSE_URL", tt.audioMuseURL)
			t.Setenv("AUDIOMUSE_API_TOKEN", tt.audioMuseAPIToken)
			t.Setenv("STATION_BANK_PATH", tt.stationBankPath)
			t.Setenv("TIMEZONE", tt.timezone)

			cfg, err := config.Load()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if cfg.AudioMuseURL != "" {
				t.Errorf("expected empty default AudioMuseURL, got %q", cfg.AudioMuseURL)
			}
			if cfg.AudioMuseAPIToken != "" {
				t.Errorf("expected empty default AudioMuseAPIToken, got %q", cfg.AudioMuseAPIToken)
			}
			if cfg.StationBankPath != "./stations" {
				t.Errorf("expected default StationBankPath './stations', got %q", cfg.StationBankPath)
			}
			if cfg.Location != time.Local {
				t.Errorf("expected Location %v, got %v", time.Local, cfg.Location)
			}
			if cfg.Timezone != time.Local.String() {
				t.Errorf("expected Timezone default %q, got %q", time.Local.String(), cfg.Timezone)
			}
		})
	}
}

func TestLoad_ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name: "missing URL",
			env: map[string]string{
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "SUBSONIC_URL is required",
		},
		{
			name: "whitespace-only URL",
			env: map[string]string{
				"SUBSONIC_URL":      "   ",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "SUBSONIC_URL is required",
		},
		{
			name: "URL missing scheme",
			env: map[string]string{
				"SUBSONIC_URL":      "localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "URL unsupported scheme",
			env: map[string]string{
				"SUBSONIC_URL":      "ftp://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "URL missing host",
			env: map[string]string{
				"SUBSONIC_URL":      "http://",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "SUBSONIC_URL with query string",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533?token=" + "url-secret",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "SUBSONIC_URL with empty query",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533?",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "SUBSONIC_URL with fragment",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533#" + "url-secret",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "missing User",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "SUBSONIC_USER is required",
		},
		{
			name: "whitespace-only User",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "   ",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "SUBSONIC_USER is required",
		},
		{
			name: "missing Password",
			env: map[string]string{
				"SUBSONIC_URL":  "http://localhost:4533",
				"SUBSONIC_USER": "admin",
			},
			wantErr: "SUBSONIC_PASSWORD is required",
		},
		{
			name: "invalid Timezone",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"TIMEZONE":          "Invalid/NonExistent_Zone",
			},
			wantErr: "invalid TIMEZONE",
		},
		{
			name: "AUDIOMUSE_URL missing scheme",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"AUDIOMUSE_URL":     "localhost:8000",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL unsupported scheme",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"AUDIOMUSE_URL":     "ftp://localhost:8000",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL missing host",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"AUDIOMUSE_URL":     "http://",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "SUBSONIC_URL unsupported scheme with userinfo secret",
			env: map[string]string{
				"SUBSONIC_URL":      "ftp://user:" + "url-secret" + "@localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
			},
			wantErr: "invalid SUBSONIC_URL",
		},
		{
			name: "AUDIOMUSE_URL with query string",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"AUDIOMUSE_URL":     "http://localhost:8000?api_token=url-secret",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL with empty query",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"AUDIOMUSE_URL":     "http://localhost:8000?",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL with fragment",
			env: map[string]string{
				"SUBSONIC_URL":      "http://localhost:4533",
				"SUBSONIC_USER":     "admin",
				"SUBSONIC_PASSWORD": "pass",
				"AUDIOMUSE_URL":     "http://localhost:8000#frag",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_API_TOKEN with newline",
			env: map[string]string{
				"SUBSONIC_URL":        "http://localhost:4533",
				"SUBSONIC_USER":       "admin",
				"SUBSONIC_PASSWORD":   "pass",
				"AUDIOMUSE_API_TOKEN": "bad\ntoken-secret",
			},
			wantErr: "invalid AUDIOMUSE_API_TOKEN",
		},
		{
			name: "AUDIOMUSE_API_TOKEN with carriage return",
			env: map[string]string{
				"SUBSONIC_URL":        "http://localhost:4533",
				"SUBSONIC_USER":       "admin",
				"SUBSONIC_PASSWORD":   "pass",
				"AUDIOMUSE_API_TOKEN": "bad\rtoken-secret",
			},
			wantErr: "invalid AUDIOMUSE_API_TOKEN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			_, err := config.Load()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("expected error containing %q, got %q", tt.wantErr, err.Error())
			}
			if strings.Contains(err.Error(), "token-secret") {
				t.Errorf("error leaked AUDIOMUSE_API_TOKEN value: %q", err.Error())
			}
			if strings.Contains(err.Error(), "url-secret") {
				t.Errorf("error leaked URL secret value: %q", err.Error())
			}
		})
	}
}

func TestLoadSeed_FromEnv_Valid(t *testing.T) {
	clearEnv(t)
	t.Setenv("AUDIOMUSE_URL", "  http://localhost:8000/  ")
	t.Setenv("AUDIOMUSE_API_TOKEN", "  test-api-token  ")
	t.Setenv("STATION_BANK_PATH", "  /custom/stations  ")

	cfg, err := config.LoadSeed()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.AudioMuseURL != "http://localhost:8000" {
		t.Errorf("expected AudioMuseURL 'http://localhost:8000', got %q", cfg.AudioMuseURL)
	}
	if cfg.AudioMuseAPIToken != "test-api-token" {
		t.Errorf("expected AudioMuseAPIToken 'test-api-token', got %q", cfg.AudioMuseAPIToken)
	}
	if cfg.StationBankPath != "/custom/stations" {
		t.Errorf("expected StationBankPath '/custom/stations', got %q", cfg.StationBankPath)
	}
}

func TestLoadSeed_Defaults(t *testing.T) {
	tests := []struct {
		name              string
		audioMuseAPIToken string
		stationBankPath   string
	}{
		{
			name:              "unset optional fields",
			audioMuseAPIToken: "",
			stationBankPath:   "",
		},
		{
			name:              "whitespace optional fields",
			audioMuseAPIToken: "   ",
			stationBankPath:   "   ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("AUDIOMUSE_URL", "https://audiomuse.example.com")
			t.Setenv("AUDIOMUSE_API_TOKEN", tt.audioMuseAPIToken)
			t.Setenv("STATION_BANK_PATH", tt.stationBankPath)

			cfg, err := config.LoadSeed()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if cfg.AudioMuseAPIToken != "" {
				t.Errorf("expected empty default AudioMuseAPIToken, got %q", cfg.AudioMuseAPIToken)
			}
			if cfg.StationBankPath != "./stations" {
				t.Errorf("expected default StationBankPath './stations', got %q", cfg.StationBankPath)
			}
		})
	}
}

func TestLoadSeed_ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "missing AUDIOMUSE_URL",
			env:     map[string]string{},
			wantErr: "AUDIOMUSE_URL is required",
		},
		{
			name: "whitespace-only AUDIOMUSE_URL",
			env: map[string]string{
				"AUDIOMUSE_URL": "   ",
			},
			wantErr: "AUDIOMUSE_URL is required",
		},
		{
			name: "AUDIOMUSE_URL missing scheme",
			env: map[string]string{
				"AUDIOMUSE_URL": "localhost:8000",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL unsupported scheme with userinfo secret",
			env: map[string]string{
				"AUDIOMUSE_URL": "ftp://user:" + "url-secret" + "@localhost:8000",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL missing host",
			env: map[string]string{
				"AUDIOMUSE_URL": "http://",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL with query string",
			env: map[string]string{
				"AUDIOMUSE_URL": "http://localhost:8000?api_token=url-secret",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL with empty query",
			env: map[string]string{
				"AUDIOMUSE_URL": "http://localhost:8000?",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_URL with fragment",
			env: map[string]string{
				"AUDIOMUSE_URL": "http://localhost:8000#frag",
			},
			wantErr: "invalid AUDIOMUSE_URL",
		},
		{
			name: "AUDIOMUSE_API_TOKEN with newline",
			env: map[string]string{
				"AUDIOMUSE_URL":       "http://localhost:8000",
				"AUDIOMUSE_API_TOKEN": "bad\ntoken-secret",
			},
			wantErr: "invalid AUDIOMUSE_API_TOKEN",
		},
		{
			name: "AUDIOMUSE_API_TOKEN with carriage return",
			env: map[string]string{
				"AUDIOMUSE_URL":       "http://localhost:8000",
				"AUDIOMUSE_API_TOKEN": "bad\rtoken-secret",
			},
			wantErr: "invalid AUDIOMUSE_API_TOKEN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			_, err := config.LoadSeed()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("expected error containing %q, got %q", tt.wantErr, err.Error())
			}
			if strings.Contains(err.Error(), "token-secret") {
				t.Errorf("error leaked AUDIOMUSE_API_TOKEN value: %q", err.Error())
			}
			if strings.Contains(err.Error(), "url-secret") {
				t.Errorf("error leaked URL secret value: %q", err.Error())
			}
		})
	}
}
