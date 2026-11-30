// Package config loads and validates AudioMoments runtime settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultStationBankPath is the fallback directory where station JSON fixtures live.
const DefaultStationBankPath = "./stations"

// Config encapsulates the runtime settings for AudioMoments.
type Config struct {
	SubsonicURL       string
	SubsonicUser      string
	SubsonicPassword  string
	AudioMuseURL      string
	AudioMuseAPIToken string
	StationBankPath   string
	Timezone          string
	Location          *time.Location
}

// SeedConfig encapsulates the environment settings required to fulfill seed stations via AudioMuse-AI.
type SeedConfig struct {
	AudioMuseURL      string
	AudioMuseAPIToken string
	StationBankPath   string
}

func parseHTTPBaseURL(envName, raw string) (*url.URL, string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, "", fmt.Errorf("invalid %s: must be a valid http or https URL", envName)
	}
	return parsed, strings.TrimRight(raw, "/"), nil
}

func loadAudioMuseSettings(requireURL bool) (string, string, error) {
	rawAudioMuseURL := strings.TrimSpace(os.Getenv("AUDIOMUSE_URL"))
	audioMuseURL := ""
	if rawAudioMuseURL == "" {
		if requireURL {
			return "", "", errors.New("AUDIOMUSE_URL is required")
		}
	} else {
		parsedAudioMuseURL, trimmed, err := parseHTTPBaseURL("AUDIOMUSE_URL", rawAudioMuseURL)
		if err != nil {
			return "", "", err
		}
		if parsedAudioMuseURL.RawQuery != "" || parsedAudioMuseURL.ForceQuery || parsedAudioMuseURL.Fragment != "" {
			return "", "", errors.New("invalid AUDIOMUSE_URL: query strings and fragments are not allowed")
		}
		audioMuseURL = trimmed
	}

	audioMuseAPIToken := strings.TrimSpace(os.Getenv("AUDIOMUSE_API_TOKEN"))
	if strings.ContainsAny(audioMuseAPIToken, "\r\n") {
		return "", "", errors.New("invalid AUDIOMUSE_API_TOKEN: must not contain control characters")
	}

	return audioMuseURL, audioMuseAPIToken, nil
}

func loadStationBankPath() string {
	stationBankPath := strings.TrimSpace(os.Getenv("STATION_BANK_PATH"))
	if stationBankPath == "" {
		return DefaultStationBankPath
	}
	return stationBankPath
}

// Load populates configuration from the process environment, validating required fields
// and parsing the target IANA timezone location.
func Load() (*Config, error) {
	rawURL := strings.TrimSpace(os.Getenv("SUBSONIC_URL"))
	if rawURL == "" {
		return nil, fmt.Errorf("SUBSONIC_URL is required")
	}
	_, subsonicURL, err := parseHTTPBaseURL("SUBSONIC_URL", rawURL)
	if err != nil {
		return nil, err
	}

	subsonicUser := strings.TrimSpace(os.Getenv("SUBSONIC_USER"))
	if subsonicUser == "" {
		return nil, fmt.Errorf("SUBSONIC_USER is required")
	}

	subsonicPassword := os.Getenv("SUBSONIC_PASSWORD")
	if subsonicPassword == "" {
		return nil, fmt.Errorf("SUBSONIC_PASSWORD is required")
	}

	audioMuseURL, audioMuseAPIToken, err := loadAudioMuseSettings(false)
	if err != nil {
		return nil, err
	}

	stationBankPath := loadStationBankPath()

	tzStr := strings.TrimSpace(os.Getenv("TIMEZONE"))
	var loc *time.Location
	if tzStr != "" {
		parsedLoc, err := time.LoadLocation(tzStr)
		if err != nil {
			return nil, fmt.Errorf("invalid TIMEZONE %q: %w", tzStr, err)
		}
		loc = parsedLoc
	} else {
		loc = time.Local
		tzStr = loc.String()
	}

	return &Config{
		SubsonicURL:       subsonicURL,
		SubsonicUser:      subsonicUser,
		SubsonicPassword:  subsonicPassword,
		AudioMuseURL:      audioMuseURL,
		AudioMuseAPIToken: audioMuseAPIToken,
		StationBankPath:   stationBankPath,
		Timezone:          tzStr,
		Location:          loc,
	}, nil
}

// LoadSeed populates and validates AudioMuse-AI seed fulfillment configuration from the environment.
func LoadSeed() (*SeedConfig, error) {
	audioMuseURL, audioMuseAPIToken, err := loadAudioMuseSettings(true)
	if err != nil {
		return nil, err
	}

	return &SeedConfig{
		AudioMuseURL:      audioMuseURL,
		AudioMuseAPIToken: audioMuseAPIToken,
		StationBankPath:   loadStationBankPath(),
	}, nil
}
